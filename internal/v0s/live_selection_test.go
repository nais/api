package v0s

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/team/teamscope"
	"github.com/nais/api/internal/workload"
	inventoryapi "github.com/nais/api/pkg/apiclient/protoapi"
	protoapi "github.com/nais/v0s/api/v0s/v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

type liveReadActor struct{ authz.AuthenticatedUser }

func (liveReadActor) IsServiceAccount() bool { return false }

type liveSelectionClient struct {
	protoapi.VulnerabilityServiceClient
	rows        []*protoapi.Workload
	findings    []*protoapi.ListFindingsRequest
	groups      []*protoapi.ListVulnerabilitiesRequest
	inventories []*protoapi.ListWorkloadsRequest
	stale       map[int]bool
}

func (c *liveSelectionClient) ListWorkloads(_ context.Context, req *protoapi.ListWorkloadsRequest, _ ...grpc.CallOption) (*protoapi.ListWorkloadsResponse, error) {
	c.inventories = append(c.inventories, proto.Clone(req).(*protoapi.ListWorkloadsRequest))
	return &protoapi.ListWorkloadsResponse{Workloads: c.rows}, nil
}

func (c *liveSelectionClient) selected(selector *protoapi.WorkloadSelector) []int {
	ids := []int{}
	for i, row := range c.rows {
		for _, ref := range selector.GetWorkloads() {
			if ref.GetName() == row.GetName() && ref.GetTeam() == row.GetTeam() && ref.GetEnvironment() == row.GetEnvironment() {
				ids = append(ids, i+1)
				break
			}
		}
	}
	return ids
}

func liveBackendPage(ctx context.Context, ids []int, size int32, token string, direction protoapi.PageDirection) ([]int, []string, *protoapi.PageInfo, error) {
	values, cursors, info, err := integerPages(ids)(ctx, size, strings.TrimPrefix(token, "opaque/backend:"), direction)
	for i := range cursors {
		cursors[i] = "opaque/backend:" + cursors[i]
	}
	return values, cursors, info, err
}

func (c *liveSelectionClient) ListFindings(ctx context.Context, req *protoapi.ListFindingsRequest, _ ...grpc.CallOption) (*protoapi.ListFindingsResponse, error) {
	c.findings = append(c.findings, proto.Clone(req).(*protoapi.ListFindingsRequest))
	ids, cursors, info, err := liveBackendPage(ctx, c.selected(req.WorkloadSelector), req.PageSize, req.PageToken, req.PageDirection)
	resp := &protoapi.ListFindingsResponse{Cursors: cursors, PageInfo: info}
	for _, id := range ids {
		row := c.rows[id-1]
		image := row.Image
		if c.stale[id] {
			image = proto.Clone(image).(*protoapi.Image)
			image.Digest = "sha256:obsolete"
		}
		resp.Findings = append(resp.Findings, &protoapi.Finding{
			Workload: &protoapi.WorkloadRef{Environment: row.Environment, Team: row.Team, Name: row.Name},
			Image:    image, VulnerabilityId: fmt.Sprintf("CVE-%d", id), Purl: "pkg:npm/example@1",
		})
	}
	return resp, err
}

func (c *liveSelectionClient) ListVulnerabilities(ctx context.Context, req *protoapi.ListVulnerabilitiesRequest, _ ...grpc.CallOption) (*protoapi.ListVulnerabilitiesResponse, error) {
	c.groups = append(c.groups, proto.Clone(req).(*protoapi.ListVulnerabilitiesRequest))
	all := c.selected(req.WorkloadSelector)
	ids, cursors, info, err := liveBackendPage(ctx, all, req.PageSize, req.PageToken, req.PageDirection)
	resp := &protoapi.ListVulnerabilitiesResponse{Cursors: cursors, PageInfo: info, TotalCount: int64(len(all))}
	for _, id := range ids {
		resp.Vulnerabilities = append(resp.Vulnerabilities, &protoapi.VulnerabilitySummary{VulnerabilityId: fmt.Sprintf("CVE-%d", id)})
	}
	return resp, err
}

func (c *liveSelectionClient) context(t *testing.T, live bool, teams ...slug.Slug) context.Context {
	t.Helper()
	roles := make([]*authz.Role, 0, len(teams))
	for _, team := range teams {
		roles = append(roles, &authz.Role{TargetTeamSlug: new(team)})
	}
	ctx := authz.ContextWithActor(t.Context(), liveReadActor{}, roles)
	ctx = WithManager(ctx, &Manager{Vulnerabilities: c, LiveSelectionEnabled: live})
	return NewLoaderContext(ctx, func(context.Context) (*inventoryapi.ListWorkloadImagesResponse, error) {
		t.Fatal("explicit selection must not load unscoped inventory")
		return nil, nil
	})
}

func liveRows() []*protoapi.Workload {
	rows := make([]*protoapi.Workload, 3)
	for i, name := range []string{"a", "b", "c"} {
		rows[i] = &protoapi.Workload{
			Environment: "dev", Team: "team", Name: name, ImageReference: "repo/" + name + ":2",
			Image: &protoapi.Image{Name: "repo/" + name, Digest: "sha256:old"},
		}
	}
	return rows
}

func liveWorkloads(names ...string) []workload.Workload {
	result := make([]workload.Workload, 0, len(names))
	for _, name := range names {
		result = append(result, orderedWorkload{name: name, environment: "dev", kind: workload.TypeApplication})
	}
	return result
}

func TestLiveSelectionRebuildsInventoryAndPreservesBackendBoundary(t *testing.T) {
	c := &liveSelectionClient{rows: liveRows()}
	ctx := c.context(t, true)
	first, err := FindingsForSelection(ctx, Scope{}, liveWorkloads("a", "b", "c"), nil, nil, new(2), nil, nil, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	groups, err := first.Vulnerabilities(ctx, new(2), nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	key := c.findings[0].GetWorkloadSelectionKey()
	if !strings.HasPrefix(key, "v1.") || c.groups[0].GetWorkloadSelectionKey() != key {
		t.Fatalf("missing/shared logical selection key: %q", key)
	}
	c.rows[0].ImageReference = "repo/a:3"
	c.rows[0].Image.Digest = "sha256:new"
	c.rows = append(c.rows, &protoapi.Workload{
		Environment: "dev", Team: "team", Name: "d", ImageReference: "repo/d:2",
		Image: &protoapi.Image{Name: "repo/d", Digest: "sha256:d"},
	})
	selected := []workload.Workload{
		orderedWorkload{name: "a", environment: "dev", kind: workload.TypeApplication, image: "repo/a:3"},
		orderedWorkload{name: "c", environment: "dev", kind: workload.TypeApplication},
		orderedWorkload{name: "d", environment: "dev", kind: workload.TypeApplication},
	}
	for _, backward := range []bool{false, true} {
		t.Run(fmt.Sprintf("backward=%v", backward), func(t *testing.T) {
			ctx := c.context(t, true)
			var after, before *pagination.Cursor
			var firstSize, lastSize *int
			if backward {
				before, lastSize = first.PageInfo.EndCursor, new(2)
			} else {
				after, firstSize = first.PageInfo.EndCursor, new(2)
			}
			start := len(c.findings)
			page, err := FindingsForSelection(ctx, Scope{}, selected, nil, nil, firstSize, after, lastSize, before, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			request := c.findings[start]
			if request.PageToken != "opaque/backend:2" || request.GetWorkloadSelectionKey() != key {
				t.Fatalf("rewritten boundary/binding: %v", request)
			}
			if len(request.WorkloadSelector.Workloads) != 3 || request.WorkloadSelector.Workloads[1].Name != "c" || request.WorkloadSelector.Workloads[2].Name != "d" {
				t.Fatalf("selector was not rebuilt: %v", request.WorkloadSelector)
			}
			want := []string{"CVE-3", "CVE-4"}
			if backward {
				want = []string{"CVE-1"}
			}
			got := []string{}
			for _, edge := range page.Edges {
				got = append(got, edge.Node.VulnerabilityIdentifier)
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Fatalf("findings (-want +got): %s", diff)
			}
			parent, err := FindingsForSelection(ctx, Scope{}, selected, nil, nil, nil, nil, nil, nil, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			after, before = groups.PageInfo.EndCursor, nil
			firstSize, lastSize = new(2), nil
			if backward {
				after, before, firstSize, lastSize = nil, groups.PageInfo.EndCursor, nil, new(2)
			}
			groupStart := len(c.groups)
			next, err := parent.Vulnerabilities(ctx, firstSize, after, lastSize, before, nil)
			if err != nil {
				t.Fatal(err)
			}
			if c.groups[groupStart].PageToken != "opaque/backend:2" || c.groups[groupStart].GetWorkloadSelectionKey() != key || next.PageInfo.TotalCount != 3 {
				t.Fatalf("group boundary/selection/total changed: %+v", next)
			}
			if backward {
				if len(next.Edges) != 1 || next.Edges[0].Node.VulnerabilityIdentifier != "CVE-1" || !next.PageInfo.HasNextPage || next.PageInfo.HasPreviousPage {
					t.Fatalf("backward PageInfo/rows: %+v", next)
				}
			} else if len(next.Edges) != 2 || next.Edges[0].Node.VulnerabilityIdentifier != "CVE-3" || next.Edges[1].Node.VulnerabilityIdentifier != "CVE-4" {
				t.Fatalf("removed workload returned: %+v", next.Edges)
			}
		})
	}
	ctx = c.context(t, true)
	empty, err := FindingsForSelection(ctx, Scope{}, []workload.Workload{}, nil, nil, new(1), first.PageInfo.EndCursor, nil, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.Edges) != 0 || empty.PageInfo.StartCursor != nil || empty.PageInfo.EndCursor != nil || empty.PageInfo.HasNextPage || empty.PageInfo.HasPreviousPage {
		t.Fatalf("empty selector leaked findings/PageInfo: %+v", empty)
	}
	emptyGroups, err := empty.Vulnerabilities(ctx, new(1), groups.PageInfo.EndCursor, nil, nil, nil)
	if err != nil || emptyGroups.PageInfo.TotalCount != 0 || len(emptyGroups.Edges) != 0 {
		t.Fatalf("empty selector leaked groups: %+v, %v", emptyGroups, err)
	}
	for _, req := range c.findings {
		if req.WorkloadSelector == nil {
			t.Fatal("omitted findings selector")
		}
	}
	for _, req := range c.groups {
		if req.WorkloadSelector == nil {
			t.Fatal("omitted group selector")
		}
	}
	if len(c.inventories) != 3 {
		t.Fatalf("expected fresh inventory for each nonempty request, got %d", len(c.inventories))
	}
}

func TestLiveCursorBindsNormalizedCriteriaAndRejectsModeChanges(t *testing.T) {
	c := &liveSelectionClient{rows: liveRows()}
	ctx := c.context(t, true, "team")
	metadata := &VulnerabilityWorkloadFilter{
		TeamScope:    &teamscope.TeamScopeInput{MemberOfViewer: new(true)},
		Environments: []string{"dev", "dev"}, Labels: []*model.LabelFilter{{Key: "owner"}, {Key: "owner"}},
	}
	filter := &VulnerabilityFindingFilter{PackageType: new("NPM"), VulnerabilityIdentifiers: []string{"CVE-2", "CVE-1", "CVE-1"}}
	first, err := FindingsForSelection(ctx, Scope{}, liveWorkloads("a", "b"), metadata, filter, new(1), nil, nil, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	groups, err := first.Vulnerabilities(ctx, new(1), nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	equivalent := &VulnerabilityWorkloadFilter{
		TeamScope:    &teamscope.TeamScopeInput{TeamSlugs: []slug.Slug{"team", "team"}},
		Environments: []string{"dev"}, Labels: []*model.LabelFilter{{Key: "owner"}},
	}
	filterEquivalent := &VulnerabilityFindingFilter{PackageType: new("npm"), VulnerabilityIdentifiers: []string{"CVE-1", "CVE-2"}}
	parent, err := FindingsForSelection(ctx, Scope{}, liveWorkloads("a", "b"), equivalent, filterEquivalent, new(2), first.PageInfo.EndCursor, nil, nil, nil, true)
	if err != nil {
		t.Fatalf("equivalent criteria rejected: %v", err)
	}
	if _, err := parent.Vulnerabilities(ctx, new(2), groups.PageInfo.EndCursor, nil, nil, &VulnerabilityOverviewOrder{Field: VulnerabilityOverviewOrderFieldSeverity, Direction: model.OrderDirectionDesc}); err != nil {
		t.Fatalf("equivalent group criteria/default order rejected: %v", err)
	}
	if _, err := parent.Vulnerabilities(ctx, new(1), first.PageInfo.EndCursor, nil, nil, nil); err == nil {
		t.Fatal("finding cursor accepted for group operation")
	}
	for _, order := range []*VulnerabilityOverviewOrder{
		{Field: VulnerabilityOverviewOrderFieldSeverity, Direction: model.OrderDirectionAsc},
		{Field: VulnerabilityOverviewOrderFieldIdentifier, Direction: model.OrderDirectionDesc},
	} {
		calls := len(c.groups)
		if _, err := parent.Vulnerabilities(ctx, new(1), groups.PageInfo.EndCursor, nil, nil, order); err == nil {
			t.Fatal("changed group order accepted")
		}
		if len(c.groups) != calls {
			t.Fatal("group wrapper was not validated before listing")
		}
	}
	for _, tt := range []struct {
		name     string
		ctx      context.Context
		scope    Scope
		metadata *VulnerabilityWorkloadFilter
		filter   *VulnerabilityFindingFilter
		order    *VulnerabilityFindingOrder
	}{
		{name: "effective memberships", ctx: c.context(t, true), metadata: metadata, filter: filter},
		{name: "explicit scope", ctx: ctx, scope: Scope{Team: "team"}, metadata: metadata, filter: filter},
		{name: "metadata", ctx: ctx, metadata: &VulnerabilityWorkloadFilter{Labels: []*model.LabelFilter{{Key: "changed"}}}, filter: filter},
		{name: "finding", ctx: ctx, metadata: metadata, filter: &VulnerabilityFindingFilter{OnlyWithFix: new(true)}},
		{name: "order", ctx: ctx, metadata: metadata, filter: filter, order: &VulnerabilityFindingOrder{Field: VulnerabilityFindingOrderFieldSeverity, Direction: model.OrderDirectionDesc}},
		{name: "live to strict", ctx: c.context(t, false), metadata: metadata, filter: filter},
		{name: "unauthenticated", ctx: t.Context(), metadata: metadata, filter: filter},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := len(c.findings)
			if _, err := FindingsForSelection(tt.ctx, tt.scope, liveWorkloads("a"), tt.metadata, tt.filter, new(1), first.PageInfo.EndCursor, nil, nil, tt.order, true); err == nil {
				t.Fatal("incompatible cursor accepted")
			}
			if len(c.findings) != calls {
				t.Fatal("wrapper was not validated before listing")
			}
			if tt.name != "unauthenticated" {
				parent, err := FindingsForSelection(tt.ctx, tt.scope, []workload.Workload{}, tt.metadata, tt.filter, nil, nil, nil, nil, nil, true)
				if err != nil {
					t.Fatal(err)
				}
				if tt.name != "order" {
					calls := len(c.groups)
					if _, err := parent.Vulnerabilities(tt.ctx, new(1), groups.PageInfo.EndCursor, nil, nil, nil); err == nil {
						t.Fatal("incompatible group criteria accepted")
					}
					if len(c.groups) != calls {
						t.Fatal("group wrapper was not validated before listing")
					}
				}
			}
		})
	}
	strictContext := c.context(t, false)
	strict, err := FindingsForSelection(strictContext, Scope{}, liveWorkloads("a", "b"), nil, nil, new(1), nil, nil, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := FindingsForSelection(ctx, Scope{}, liveWorkloads("a", "b"), nil, nil, new(1), strict.PageInfo.EndCursor, nil, nil, nil, true); err == nil || !strings.Contains(err.Error(), "restart without a cursor") {
		t.Fatalf("strict cursor requires explicit restart: %v", err)
	}
	if _, err := FindingsForSelection(strictContext, Scope{}, liveWorkloads("a"), nil, nil, new(1), strict.PageInfo.EndCursor, nil, nil, nil, true); err == nil {
		t.Fatal("strict inventory binding changed")
	}
	if _, err := FindingsForSelection(strictContext, Scope{}, liveWorkloads("a", "b"), nil, nil, new(2), strict.PageInfo.EndCursor, nil, nil, nil, true); err != nil {
		t.Fatalf("strict continuation broken: %v", err)
	}
	if c.findings[len(c.findings)-1].WorkloadSelectionKey != nil {
		t.Fatal("strict mode sent live key")
	}
}

func TestLiveFindingRefillKeepsRequestSelectionAndRejectsStaleImages(t *testing.T) {
	c := &liveSelectionClient{rows: liveRows(), stale: map[int]bool{1: true}}
	ctx := c.context(t, true)
	first, err := FindingsForSelection(ctx, Scope{}, liveWorkloads("a", "b", "c"), nil, nil, new(1), nil, nil, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Edges) != 1 || first.Edges[0].Node.VulnerabilityIdentifier != "CVE-2" || !first.PageInfo.HasNextPage || first.PageInfo.HasPreviousPage {
		t.Fatalf("stale rows changed retained page: %+v", first)
	}
	if len(c.findings) != 2 || c.findings[1].PageToken != "opaque/backend:2" {
		t.Fatalf("expected bounded refill: %v", c.findings)
	}
	back, err := FindingsForSelection(ctx, Scope{}, liveWorkloads("a", "b", "c"), nil, nil, nil, nil, new(1), first.PageInfo.StartCursor, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Edges) != 0 || back.PageInfo.StartCursor != nil || back.PageInfo.EndCursor != nil || back.PageInfo.HasPreviousPage || !back.PageInfo.HasNextPage {
		t.Fatalf("discarded rows caused phantom PageInfo: %+v", back.PageInfo)
	}
	for _, req := range c.findings {
		if !proto.Equal(req.WorkloadSelector, c.findings[0].WorkloadSelector) || req.GetWorkloadSelectionKey() != c.findings[0].GetWorkloadSelectionKey() {
			t.Fatalf("refill/probe changed selector or key: %v", req)
		}
	}
}

func TestLivePackageCriteriaContinuation(t *testing.T) {
	for _, tt := range []struct {
		name, first, equivalent, changed string
	}{
		{"unversioned", "pkg:npm/d?arch=x#src", "pkg:npm/d", "pkg:npm/other"},
		{"versioned", "pkg:npm/d@1?b=y&a=x", "pkg:npm/d@1?a=x&b=y", "pkg:npm/d@1?a=x&b=z"},
		{"versioned subpath", "pkg:npm/d@1?b=y&a=x#src", "pkg:npm/d@1?a=x&b=y#src", "pkg:npm/d@1?a=x&b=y#other"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := &liveSelectionClient{rows: liveRows()}
			ctx := c.context(t, true)
			firstFilter := &VulnerabilityFindingFilter{Package: new(tt.first)}
			first, err := FindingsForSelection(ctx, Scope{}, liveWorkloads("a", "b"), nil, firstFilter, new(1), nil, nil, nil, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			groups, err := first.Vulnerabilities(ctx, new(1), nil, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if c.findings[0].Filter.Package != tt.first || c.groups[0].Filter.Package != tt.first || *firstFilter.Package != tt.first {
				t.Fatal("binding normalization mutated the request filter")
			}
			next, err := FindingsForSelection(ctx, Scope{}, liveWorkloads("a", "b"), nil, &VulnerabilityFindingFilter{Package: new(tt.equivalent)}, new(1), first.PageInfo.EndCursor, nil, nil, nil, true)
			if err != nil || len(next.Edges) != 1 || next.Edges[0].Node.VulnerabilityIdentifier != "CVE-2" {
				t.Fatalf("equivalent package continuation: %+v, %v", next, err)
			}
			nextGroups, err := next.Vulnerabilities(ctx, new(1), groups.PageInfo.EndCursor, nil, nil, nil)
			if err != nil || len(nextGroups.Edges) != 1 || nextGroups.Edges[0].Node.VulnerabilityIdentifier != "CVE-2" {
				t.Fatalf("equivalent package group continuation: %+v, %v", nextGroups, err)
			}
			calls := len(c.findings)
			changed := &VulnerabilityFindingFilter{Package: new(tt.changed)}
			if _, err := FindingsForSelection(ctx, Scope{}, liveWorkloads("a", "b"), nil, changed, new(1), first.PageInfo.EndCursor, nil, nil, nil, true); err == nil {
				t.Fatal("different package criterion accepted")
			}
			if len(c.findings) != calls {
				t.Fatal("changed package reached backend list")
			}
			parent, err := FindingsForSelection(ctx, Scope{}, liveWorkloads("a", "b"), nil, changed, nil, nil, nil, nil, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			groupCalls := len(c.groups)
			if _, err := parent.Vulnerabilities(ctx, new(1), groups.PageInfo.EndCursor, nil, nil, nil); err == nil {
				t.Fatal("different group package criterion accepted")
			}
			if len(c.groups) != groupCalls {
				t.Fatal("changed group package reached backend list")
			}
			strictCtx := c.context(t, false)
			strict, err := FindingsForSelection(strictCtx, Scope{}, liveWorkloads("a", "b"), nil, firstFilter, new(1), nil, nil, nil, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := FindingsForSelection(strictCtx, Scope{}, liveWorkloads("a", "b"), nil, &VulnerabilityFindingFilter{Package: new(tt.equivalent)}, new(1), strict.PageInfo.EndCursor, nil, nil, nil, true); err == nil {
				t.Fatal("strict package binding was normalized")
			}
		})
	}
}
