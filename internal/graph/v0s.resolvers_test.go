package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/99designs/gqlgen/graphql/handler"
	"github.com/99designs/gqlgen/graphql/handler/transport"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/graph/gengql"
	"github.com/nais/api/internal/kubernetes"
	"github.com/nais/api/internal/kubernetes/fake"
	"github.com/nais/api/internal/kubernetes/watcher"
	"github.com/nais/api/internal/v0s"
	"github.com/nais/api/internal/workload/application"
	"github.com/nais/api/internal/workload/job"
	inventoryapi "github.com/nais/api/pkg/apiclient/protoapi"
	protoapi "github.com/nais/v0s/api/v0s/v1"
	logrustest "github.com/sirupsen/logrus/hooks/test"
	"google.golang.org/grpc"
)

type findingSelectionActor struct{ authz.AuthenticatedUser }

type findingSelectionClient struct {
	protoapi.VulnerabilityServiceClient
	t                    *testing.T
	manager              *v0s.Manager
	findings, groups     atomic.Int32
	summaries, workloads atomic.Int32
}

func (c *findingSelectionClient) checkSelector(selector *protoapi.WorkloadSelector) {
	c.t.Helper()
	if selector == nil {
		c.t.Error("missing explicit workload selector")
	}
	for _, ref := range selector.GetWorkloads() {
		if ref.Environment != "dev" || ref.Team != "team" || ref.Name != "app" {
			c.t.Errorf("invalid current selection: %v", selector)
		}
	}
}

func selectionImage() *protoapi.Image {
	return &protoapi.Image{Name: "repo/app", Digest: "sha256:app", Status: protoapi.ImageStatus_IMAGE_STATUS_SCANNED}
}

func (c *findingSelectionClient) ListWorkloads(_ context.Context, req *protoapi.ListWorkloadsRequest, _ ...grpc.CallOption) (*protoapi.ListWorkloadsResponse, error) {
	c.workloads.Add(1)
	c.checkSelector(req.WorkloadSelector)
	return &protoapi.ListWorkloadsResponse{Workloads: []*protoapi.Workload{{
		Environment: "dev", Team: "team", Name: "app", ImageReference: "repo/app:2", Image: selectionImage(),
	}}}, nil
}

func (c *findingSelectionClient) ListFindings(_ context.Context, req *protoapi.ListFindingsRequest, _ ...grpc.CallOption) (*protoapi.ListFindingsResponse, error) {
	c.findings.Add(1)
	c.checkSelector(req.WorkloadSelector)
	resp := &protoapi.ListFindingsResponse{PageInfo: &protoapi.PageInfo{}}
	if len(req.WorkloadSelector.GetWorkloads()) == 0 {
		return resp, nil
	}
	resp.PackageTypeCounts = []*protoapi.PackageTypeCount{{Value: "npm", Count: 1}}
	if req.PageToken == "" {
		resp.Findings = []*protoapi.Finding{{
			Workload: &protoapi.WorkloadRef{Environment: "dev", Team: "team", Name: "app"}, Image: selectionImage(),
			VulnerabilityId: "CVE-A", Purl: "pkg:npm/example@1", Severity: protoapi.Severity_SEVERITY_HIGH,
		}}
		resp.Cursors = []string{"finding-a"}
	}
	return resp, nil
}

func (c *findingSelectionClient) ListVulnerabilities(_ context.Context, req *protoapi.ListVulnerabilitiesRequest, _ ...grpc.CallOption) (*protoapi.ListVulnerabilitiesResponse, error) {
	c.groups.Add(1)
	c.checkSelector(req.WorkloadSelector)
	if (req.GetWorkloadSelectionKey() != "") != c.manager.LiveSelectionEnabled {
		c.t.Error("incorrect strict/live selection binding")
	}
	resp := &protoapi.ListVulnerabilitiesResponse{PageInfo: &protoapi.PageInfo{}}
	if len(req.WorkloadSelector.GetWorkloads()) == 0 {
		return resp, nil
	}
	resp.TotalCount = 2
	a := &protoapi.VulnerabilitySummary{VulnerabilityId: "CVE-A", Severity: protoapi.Severity_SEVERITY_HIGH, FindingCount: 1, AffectedWorkloadCount: 1}
	b := &protoapi.VulnerabilitySummary{VulnerabilityId: "CVE-B", Severity: protoapi.Severity_SEVERITY_LOW, FindingCount: 1, AffectedWorkloadCount: 1}
	if req.PageDirection == protoapi.PageDirection_PAGE_DIRECTION_BACKWARD {
		if req.PageToken == "group-b" {
			resp.Vulnerabilities, resp.Cursors = []*protoapi.VulnerabilitySummary{a}, []string{"group-a"}
		}
		resp.PageInfo.HasNextPage = true
	} else {
		switch req.PageToken {
		case "":
			resp.Vulnerabilities, resp.Cursors = []*protoapi.VulnerabilitySummary{a, b}, []string{"group-a", "group-b"}
		case "group-a":
			resp.Vulnerabilities, resp.Cursors = []*protoapi.VulnerabilitySummary{b}, []string{"group-b"}
			resp.PageInfo.HasPreviousPage = true
		default:
			resp.PageInfo.HasPreviousPage = true
		}
	}
	return resp, nil
}

func (c *findingSelectionClient) CountFindings(_ context.Context, req *protoapi.CountFindingsRequest, _ ...grpc.CallOption) (*protoapi.CountFindingsResponse, error) {
	count := int64(1)
	if len(req.Filter.Severities) == 1 && req.Filter.Severities[0] != protoapi.Severity_SEVERITY_HIGH {
		count = 0
	}
	return &protoapi.CountFindingsResponse{Buckets: []*protoapi.CountFindingsResponse_Bucket{{Key: "dev/team/app", Count: count}}}, nil
}

func (c *findingSelectionClient) GetSummary(_ context.Context, req *protoapi.GetSummaryRequest, _ ...grpc.CallOption) (*protoapi.GetSummaryResponse, error) {
	c.summaries.Add(1)
	c.checkSelector(req.WorkloadSelector)
	count := int64(len(req.WorkloadSelector.Workloads))
	return &protoapi.GetSummaryResponse{
		FindingCount: count, UniqueVulnerabilityCount: count,
		SeverityCounts: &protoapi.VulnerabilitySeverityCounts{High: count},
		Coverage:       &protoapi.WorkloadCoverage{TotalWorkloadCount: count, ScannedCount: count},
	}, nil
}

type findingSelectionResponse struct {
	Errors []json.RawMessage
	Data   struct {
		Selection struct {
			Nodes    []struct{ VulnerabilityIdentifier string }
			PageInfo struct {
				TotalCount int
				EndCursor  string
			}
			Facets struct {
				PackageTypes []struct {
					Value string
					Count int
				}
			}
			Summary         struct{ FindingCount int64 }
			Vulnerabilities struct {
				Nodes    []struct{ VulnerabilityIdentifier string }
				PageInfo struct {
					TotalCount                   int
					HasNextPage, HasPreviousPage bool
					StartCursor, EndCursor       string
				}
			}
		}
	}
}

func newFindingSelectionQuery(t *testing.T) (*findingSelectionClient, func(string, map[string]any) findingSelectionResponse) {
	t.Helper()
	log, _ := logrustest.NewNullLogger()
	scheme, err := kubernetes.NewScheme()
	if err != nil {
		t.Fatal(err)
	}
	fixtures := fstest.MapFS{"dev/team/app.yaml": {Data: []byte(`apiVersion: nais.io/v1alpha1
kind: Application
metadata:
  name: app
  namespace: team
spec:
  image: repo/app:2
`)}}
	mgr, err := watcher.NewManager(scheme, kubernetes.ClusterConfigMap{"dev": nil}, log, watcher.WithClientCreator(fake.Clients(fixtures)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() { cancel(); mgr.Stop() })
	apps := application.NewWatcher(ctx, mgr)
	jobs := job.NewWatcher(ctx, mgr)
	waitCtx, waitCancel := context.WithTimeout(ctx, 5*time.Second)
	defer waitCancel()
	if !mgr.WaitForReady(waitCtx) {
		t.Fatal("timed out waiting for workload inventory")
	}
	ctx = application.NewLoaderContext(ctx, apps, nil, nil, log)
	ctx = job.NewLoaderContext(ctx, jobs, nil)
	ctx = authz.ContextWithActor(ctx, findingSelectionActor{}, nil)
	c := &findingSelectionClient{t: t}
	c.manager = &v0s.Manager{Vulnerabilities: c, LiveSelectionEnabled: true}
	ctx = v0s.WithManager(ctx, c.manager)
	server := handler.New(gengql.NewExecutableSchema(gengql.Config{Resolvers: NewResolver("test", nil)}))
	server.AddTransport(transport.POST{})
	return c, func(query string, variables map[string]any) findingSelectionResponse {
		t.Helper()
		body, err := json.Marshal(map[string]any{"query": query, "variables": variables})
		if err != nil {
			t.Fatal(err)
		}
		requestCtx := v0s.NewLoaderContext(ctx, func(context.Context) (*inventoryapi.ListWorkloadImagesResponse, error) {
			t.Error("global selection fetched unscoped inventory")
			return nil, nil
		})
		request := httptest.NewRequest("POST", "/graphql", bytes.NewReader(body)).WithContext(requestCtx)
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		server.ServeHTTP(recorder, request)
		var response findingSelectionResponse
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatalf("invalid response: %s, %v", recorder.Body.String(), err)
		}
		if recorder.Code != 200 {
			t.Fatalf("GraphQL HTTP error: %s", recorder.Body.String())
		}
		return response
	}
}

func TestGlobalCVESelectionSkipsFindingsPage(t *testing.T) {
	for _, tt := range []struct {
		name, fields string
		summary      bool
		strict       bool
	}{
		{name: "CVE only"},
		{name: "CVE and summary", fields: "summary { findingCount }", summary: true},
		{name: "strict CVE and summary", fields: "summary { findingCount }", summary: true, strict: true},
		{name: "aliases fragments and skipped dependencies", fields: `
			...SkippedFindings @skip(if: $skip)
			nodes @include(if: $include) { vulnerabilityIdentifier }
			... on VulnerabilityFindingConnection { summary { findingCount } }
			__typename`, summary: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, query := newFindingSelectionQuery(t)
			c.manager.LiveSelectionEnabled = !tt.strict
			text := `query {
				selection: vulnerabilityFindings(filter: {teamScope: {teamSlugs: ["team"]}}) {
					` + tt.fields + `
					vulnerabilities: vulnerabilities(first: 1) { ...Groups }
				}
			}
			fragment Groups on VulnerabilityOverviewConnection {
				nodes { vulnerabilityIdentifier } pageInfo { totalCount hasNextPage endCursor }
			}`
			if strings.Contains(tt.fields, "SkippedFindings") {
				text = strings.Replace(text, "query {", "query($skip: Boolean!, $include: Boolean!) {", 1)
				text += `fragment SkippedFindings on VulnerabilityFindingConnection {
					edges { node { vulnerabilityIdentifier } }
					pageInfo { totalCount }
					facets { packageTypes { value count } }
				}`
			}
			var variables map[string]any
			if strings.Contains(tt.fields, "SkippedFindings") {
				variables = map[string]any{"skip": true, "include": false}
			}
			got := query(text, variables)
			if len(got.Errors) > 0 {
				t.Fatalf("GraphQL errors: %s", got.Errors)
			}
			if c.findings.Load() != 0 || c.groups.Load() != 1 || c.workloads.Load() != 1 {
				t.Fatalf("RPCs: findings=%d, groups=%d, inventory=%d", c.findings.Load(), c.groups.Load(), c.workloads.Load())
			}
			page := got.Data.Selection.Vulnerabilities
			if page.PageInfo.TotalCount != 2 || !page.PageInfo.HasNextPage || len(page.Nodes) != 1 || page.Nodes[0].VulnerabilityIdentifier != "CVE-A" {
				t.Fatalf("wrong CVE page: %+v", page)
			}
			if tt.summary && (c.summaries.Load() != 1 || got.Data.Selection.Summary.FindingCount != 1) {
				t.Fatal("summary did not use independent full-selection aggregation")
			}
		})
	}
}

func TestGlobalFindingSelectionLoadsRequiredPageOnce(t *testing.T) {
	for _, fields := range []string{
		`nodes { vulnerabilityIdentifier }`,
		`pageInfo { totalCount }`,
		`facets { packageTypes { value count } }`,
		`nodes { vulnerabilityIdentifier } edges { node { vulnerabilityIdentifier } }
			pageInfo { totalCount } facets { packageTypes { value count } }
			other: facets { packageTypes { value count } }`,
		`...Findings @include(if: $include)`,
	} {
		t.Run(fields, func(t *testing.T) {
			c, query := newFindingSelectionQuery(t)
			text := `query { selection: vulnerabilityFindings(filter: {teamScope: {teamSlugs: ["team"]}}) {
				` + fields + ` vulnerabilities { nodes { vulnerabilityIdentifier } pageInfo { totalCount } }
			} }`
			if strings.Contains(fields, "...Findings") {
				text = strings.Replace(text, "query {", "query($include: Boolean!) {", 1)
				text += `fragment Findings on VulnerabilityFindingConnection { nodes { vulnerabilityIdentifier } }`
			}
			got := query(text, map[string]any{"include": true})
			if len(got.Errors) > 0 {
				t.Fatalf("GraphQL errors: %s", got.Errors)
			}
			if c.findings.Load() != 1 || c.groups.Load() != 1 {
				t.Fatalf("findings=%d, groups=%d", c.findings.Load(), c.groups.Load())
			}
			if strings.Contains(fields, "nodes") && (len(got.Data.Selection.Nodes) != 1 || got.Data.Selection.Nodes[0].VulnerabilityIdentifier != "CVE-A") {
				t.Fatal("findings rows changed")
			}
			if strings.Contains(fields, "facets") {
				packages := got.Data.Selection.Facets.PackageTypes
				if len(packages) != 1 || packages[0].Value != "npm" || packages[0].Count != 1 {
					t.Fatalf("package facets changed: %+v", packages)
				}
			}
			if strings.Contains(fields, "pageInfo") && got.Data.Selection.PageInfo.TotalCount != 1 {
				t.Fatal("findings total changed")
			}
		})
	}
}

func TestGlobalCVESelectionPaginationAndEmptySelector(t *testing.T) {
	c, query := newFindingSelectionQuery(t)
	text := `query($first: Int, $after: Cursor, $last: Int, $before: Cursor) {
		selection: vulnerabilityFindings(filter: {teamScope: {teamSlugs: ["team"]}}) {
			vulnerabilities(first: $first, after: $after, last: $last, before: $before) {
				nodes { vulnerabilityIdentifier }
				pageInfo { totalCount hasNextPage hasPreviousPage startCursor endCursor }
			}
		}
	}`
	first := query(text, map[string]any{"first": 1})
	next := query(text, map[string]any{"first": 1, "after": first.Data.Selection.Vulnerabilities.PageInfo.EndCursor})
	back := query(text, map[string]any{"last": 1, "before": next.Data.Selection.Vulnerabilities.PageInfo.StartCursor})
	for i, page := range []findingSelectionResponse{first, next, back} {
		if len(page.Errors) > 0 || page.Data.Selection.Vulnerabilities.PageInfo.TotalCount != 2 {
			t.Fatalf("page %d failed: %+v", i, page)
		}
	}
	if back.Data.Selection.Vulnerabilities.Nodes[0].VulnerabilityIdentifier != "CVE-A" || c.findings.Load() != 0 {
		t.Fatal("roundtrip loaded findings or changed rows")
	}
	empty := query(strings.ReplaceAll(text, `["team"]`, `[]`), map[string]any{"first": 1})
	if len(empty.Errors) > 0 || len(empty.Data.Selection.Vulnerabilities.Nodes) != 0 || empty.Data.Selection.Vulnerabilities.PageInfo.TotalCount != 0 || c.findings.Load() != 0 {
		t.Fatalf("empty selector leaked: %+v", empty)
	}
}

func TestGlobalCVESelectionStillValidatesParentPagination(t *testing.T) {
	for _, args := range []string{
		"first: 0", "first: 201", "last: 1",
		`first: 1, before: "invalid"`, `after: "invalid"`,
		`orderBy: {field: SEVERITY, direction: DESC}, first: 0`,
	} {
		t.Run(args, func(t *testing.T) {
			c, query := newFindingSelectionQuery(t)
			got := query(`{ selection: vulnerabilityFindings(`+args+`, filter: {teamScope: {teamSlugs: ["team"]}}) {
				vulnerabilities { nodes { vulnerabilityIdentifier } }
			} }`, nil)
			if len(got.Errors) == 0 || c.findings.Load() != 0 || c.groups.Load() != 0 {
				t.Fatalf("invalid parent pagination was ignored: %+v", got)
			}
		})
	}
}

func TestGlobalCVESelectionStillValidatesParentCursorBinding(t *testing.T) {
	c, query := newFindingSelectionQuery(t)
	first := query(`{ selection: vulnerabilityFindings(filter: {teamScope: {teamSlugs: ["team"]}}) {
		pageInfo { endCursor }
	} }`, nil)
	if len(first.Errors) > 0 || first.Data.Selection.PageInfo.EndCursor == "" {
		t.Fatalf("failed to create finding cursor: %+v", first)
	}
	text := `query($after: Cursor, $filter: VulnerabilityFindingsFilter) {
		selection: vulnerabilityFindings(after: $after, filter: $filter) {
			vulnerabilities { nodes { vulnerabilityIdentifier } pageInfo { totalCount } }
		}
	}`
	variables := map[string]any{
		"after":  first.Data.Selection.PageInfo.EndCursor,
		"filter": map[string]any{"teamScope": map[string]any{"teamSlugs": []string{"team"}}},
	}
	next := query(text, variables)
	if len(next.Errors) > 0 || c.findings.Load() != 1 || c.groups.Load() != 1 {
		t.Fatalf("valid unused finding cursor was rejected or fetched: %+v", next)
	}
	variables["filter"] = map[string]any{
		"teamScope": map[string]any{"teamSlugs": []string{"team"}}, "packageType": "npm",
	}
	rejected := query(text, variables)
	if len(rejected.Errors) == 0 || c.findings.Load() != 1 || c.groups.Load() != 1 {
		t.Fatalf("unused finding cursor binding was not validated: %+v", rejected)
	}
}

func TestGlobalCVESelectionAliasesSkipFindingsPage(t *testing.T) {
	c, query := newFindingSelectionQuery(t)
	got := query(`{ selection: vulnerabilityFindings(filter: {teamScope: {teamSlugs: ["team"]}}) {
		groups: vulnerabilities { nodes { vulnerabilityIdentifier } pageInfo { totalCount } }
		aggregate: summary { findingCount }
	} }`, nil)
	if len(got.Errors) > 0 || c.findings.Load() != 0 || c.groups.Load() != 1 || c.summaries.Load() != 1 {
		t.Fatalf("aliased independent fields fetched findings or failed: %+v", got)
	}
}
