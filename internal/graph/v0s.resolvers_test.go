package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/99designs/gqlgen/graphql/handler"
	"github.com/99designs/gqlgen/graphql/handler/transport"
	"github.com/google/go-cmp/cmp"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/graph/gengql"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/kubernetes"
	"github.com/nais/api/internal/kubernetes/fake"
	"github.com/nais/api/internal/kubernetes/watcher"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/team"
	"github.com/nais/api/internal/team/teamscope"
	"github.com/nais/api/internal/v0s"
	"github.com/nais/api/internal/workload"
	"github.com/nais/api/internal/workload/application"
	"github.com/nais/api/internal/workload/job"
	inventoryapi "github.com/nais/api/pkg/apiclient/protoapi"
	protoapi "github.com/nais/v0s/api/v0s/v1"
	"github.com/prometheus/client_golang/prometheus"
	logrustest "github.com/sirupsen/logrus/hooks/test"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type findingSelectionActor struct{ authz.AuthenticatedUser }

type findingSelectionClient struct {
	protoapi.VulnerabilityServiceClient
	t                    testing.TB
	workloadContext      context.Context
	manager              *v0s.Manager
	findings, groups     atomic.Int32
	summaries, workloads atomic.Int32
	extraWorkloads       []*protoapi.Workload
	overviews, counts    atomic.Int32
	facetCount           func(*protoapi.Workload, *protoapi.FindingFilter) int64
	summaryError         error
	summaryCheck         func(*protoapi.GetSummaryRequest)
	additionalSelection  []*protoapi.WorkloadRef
}

func (c *findingSelectionClient) checkSelector(selector *protoapi.WorkloadSelector) {
	c.t.Helper()
	if selector == nil {
		c.t.Error("missing explicit workload selector")
	}
	for _, ref := range selector.GetWorkloads() {
		allowed := false
		for _, selected := range c.additionalSelection {
			allowed = allowed || proto.Equal(ref, selected)
		}
		for _, row := range c.extraWorkloads {
			allowed = allowed || row.Environment == ref.Environment && row.Team == ref.Team && row.Name == ref.Name
		}
		if !allowed && (ref.Environment != "dev" || ref.Team != "team" || ref.Name != "app") {
			c.t.Errorf("invalid current selection: %v", selector)
		}
	}
}

func selectionImage() *protoapi.Image {
	return &protoapi.Image{Name: "repo/app", Digest: "sha256:app", Status: protoapi.ImageStatus_IMAGE_STATUS_SCANNED}
}

func (c *findingSelectionClient) workloadRows() []*protoapi.Workload {
	return append([]*protoapi.Workload{{
		Environment: "dev", Team: "team", Name: "app", ImageReference: "repo/app:2", Image: selectionImage(),
		FindingCounts: &protoapi.WorkloadFindingCounts{
			FindingCount: 1, UniqueVulnerabilityCount: 1,
			SeverityCounts: &protoapi.VulnerabilitySeverityCounts{High: 1},
		},
	}}, c.extraWorkloads...)
}

func (c *findingSelectionClient) ListWorkloads(_ context.Context, req *protoapi.ListWorkloadsRequest, _ ...grpc.CallOption) (*protoapi.ListWorkloadsResponse, error) {
	c.workloads.Add(1)
	c.checkSelector(req.WorkloadSelector)
	rows := c.workloadRows()
	if req.GetOverview() != nil {
		c.overviews.Add(1)
		if c.facetCount != nil {
			for i, row := range rows {
				rows[i] = proto.CloneOf(row)
				rows[i].FindingCounts.FindingCount = c.facetCount(row, req.GetOverview().GetFindingFilter())
			}
		}
	}
	return &protoapi.ListWorkloadsResponse{Workloads: rows}, nil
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
			Workload: req.WorkloadSelector.Workloads[0], Image: selectionImage(),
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
	c.counts.Add(1)
	if req.GetGroupBy() != protoapi.CountFindingsRequest_GROUP_BY_WORKLOAD {
		c.t.Errorf("expected counts grouped by workload: %v", req)
	}
	count := int64(1)
	if len(req.Filter.Severities) == 1 && req.Filter.Severities[0] != protoapi.Severity_SEVERITY_HIGH {
		count = 0
	}
	rows := c.workloadRows()
	buckets := make([]*protoapi.CountFindingsResponse_Bucket, 0, len(rows))
	for _, row := range rows {
		rowCount := count
		if c.facetCount != nil {
			rowCount = c.facetCount(row, req.Filter)
		}
		buckets = append(buckets, &protoapi.CountFindingsResponse_Bucket{
			Key: row.Environment + "/" + row.Team + "/" + row.Name, Count: rowCount,
		})
	}
	return &protoapi.CountFindingsResponse{Buckets: buckets}, nil
}

func (c *findingSelectionClient) GetSummary(_ context.Context, req *protoapi.GetSummaryRequest, _ ...grpc.CallOption) (*protoapi.GetSummaryResponse, error) {
	c.summaries.Add(1)
	c.checkSelector(req.WorkloadSelector)
	if c.summaryCheck != nil {
		c.summaryCheck(req)
	}
	if c.summaryError != nil {
		return nil, c.summaryError
	}
	count := int64(len(req.WorkloadSelector.Workloads))
	return &protoapi.GetSummaryResponse{
		FindingCount: count, UniqueVulnerabilityCount: count,
		SeverityCounts: &protoapi.VulnerabilitySeverityCounts{High: count},
		Coverage:       &protoapi.WorkloadCoverage{TotalWorkloadCount: count, ScannedCount: count},
	}, nil
}

type findingSelectionFields struct {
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
		AffectedWorkloadEnvironments []model.StringFacetItem
		AssessmentStatus             v0s.VulnerabilityAssessmentCounts
	}
	Summary struct {
		FindingCount                     int64
		CountsBySeverity                 v0s.VulnerabilitySeverityCounts
		KnownExploitedVulnerabilityCount int64
		KnownExploitedWorkloadCount      int64
		Coverage                         workload.VulnerabilityCoverageCounts
	}
	Vulnerabilities struct {
		Nodes    []struct{ VulnerabilityIdentifier string }
		PageInfo struct {
			TotalCount                   int
			HasNextPage, HasPreviousPage bool
			StartCursor, EndCursor       string
		}
	}
	AffectedWorkloads struct {
		Nodes []struct {
			Name      string
			Selection *findingSelectionFields
		}
		PageInfo struct{ TotalCount int }
	}
}

type findingSelectionResponse struct {
	Errors []json.RawMessage
	Data   struct {
		Selection findingSelectionFields
		Team      struct {
			Selection   findingSelectionFields
			Workloads   teamWorkloadSelection
			Environment struct {
				Selection findingSelectionFields
				Workload  struct{ Selection findingSelectionFields }
			}
		}
	}
}

type teamWorkloadSelection struct {
	Nodes    []struct{ Name string }
	PageInfo struct {
		TotalCount, PageStart, PageEnd int
		HasNextPage, HasPreviousPage   bool
		StartCursor, EndCursor         string
	}
	Facets struct {
		VulnerabilityCoverage workload.VulnerabilityCoverageCounts
	}
}

func newFindingSelectionQuery(t *testing.T) (*findingSelectionClient, func(string, map[string]any) findingSelectionResponse) {
	t.Helper()
	return newFindingSelectionQueryWithFixtures(t, nil)
}

type findingSelectionResolvers struct{ *Resolver }

func (r findingSelectionResolvers) Query() gengql.QueryResolver {
	return findingSelectionQueryResolver{QueryResolver: r.Resolver.Query()}
}

func (r findingSelectionResolvers) Team() gengql.TeamResolver {
	return findingSelectionTeamResolver{TeamResolver: r.Resolver.Team()}
}

type findingSelectionQueryResolver struct{ gengql.QueryResolver }

func (findingSelectionQueryResolver) Team(_ context.Context, name slug.Slug) (*team.Team, error) {
	return &team.Team{Slug: name}, nil
}

type findingSelectionTeamResolver struct{ gengql.TeamResolver }

func (findingSelectionTeamResolver) Environment(_ context.Context, obj *team.Team, name string) (*team.TeamEnvironment, error) {
	return &team.TeamEnvironment{TeamSlug: obj.Slug, EnvironmentName: name}, nil
}

func newFindingSelectionQueryWithFixtures(t testing.TB, extraFixtures fstest.MapFS) (*findingSelectionClient, func(string, map[string]any) findingSelectionResponse) {
	t.Helper()
	return newFindingSelectionQueryWithActor(t, extraFixtures, findingSelectionActor{})
}

func newFindingSelectionQueryWithActor(t testing.TB, extraFixtures fstest.MapFS, actor authz.AuthenticatedUser, metrics ...*Metrics) (*findingSelectionClient, func(string, map[string]any) findingSelectionResponse) {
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
	maps.Copy(fixtures, extraFixtures)
	clusters := kubernetes.ClusterConfigMap{"dev": nil}
	for path := range extraFixtures {
		cluster, _, _ := strings.Cut(path, "/")
		clusters[cluster] = nil
	}
	mgr, err := watcher.NewManager(scheme, clusters, log, watcher.WithClientCreator(fake.Clients(fixtures)))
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
	ctx = authz.ContextWithActor(ctx, actor, nil)
	c := &findingSelectionClient{t: t, workloadContext: ctx}
	c.manager = &v0s.Manager{Vulnerabilities: c, LiveSelectionEnabled: true}
	ctx = v0s.WithManager(ctx, c.manager)
	server := handler.New(gengql.NewExecutableSchema(gengql.Config{Resolvers: findingSelectionResolvers{NewResolver("test", nil)}}))
	server.AddTransport(transport.POST{})
	for _, m := range metrics {
		server.Use(m)
	}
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

type unavailableVulnerabilityClient struct {
	protoapi.VulnerabilityServiceClient
}

func (unavailableVulnerabilityClient) GetVulnerability(context.Context, *protoapi.GetVulnerabilityRequest, ...grpc.CallOption) (*protoapi.GetVulnerabilityResponse, error) {
	return nil, status.Error(codes.Unavailable, "backend unavailable")
}

func TestUnavailableV0sDoesNotAffectWorkloadInventory(t *testing.T) {
	client, query := newFindingSelectionQuery(t)
	assertError := func(operation, message string) {
		t.Helper()
		result := query(operation, nil)
		if len(result.Errors) != 1 {
			t.Fatalf("want one GraphQL error (%q), got %s", message, result.Errors)
		}
		var got struct{ Message string }
		if err := json.Unmarshal(result.Errors[0], &got); err != nil || got.Message != message {
			t.Fatalf("want GraphQL error %q, got %s", message, result.Errors[0])
		}
	}

	client.manager.Vulnerabilities = nil
	assertError(`{ vulnerabilityFindings(filter: {teamScope: {teamSlugs: ["team"]}}) { summary { findingCount } } }`, "Vulnerability data is not configured.")
	assertError(`{ team(slug: "team") { workloads { facets { vulnerabilityCoverage { scanned } } } } }`, "Vulnerability data is not configured.")
	assertError(`mutation {
		deleteVulnerabilitySuppressions(input: {team: "team", keys: [{
			environment: "dev", workload: "app", imageName: "repo/app",
			packageKey: "pkg:npm/example", vulnerabilityIdentifier: "CVE-A"
		}]}) { deleted { workloadName } }
	}`, "Assessment writes are not configured.")
	client.manager.Vulnerabilities = unavailableVulnerabilityClient{}
	assertError(`{ vulnerability(identifier: "CVE-A") { identifier } }`, "Vulnerability data is temporarily unavailable. Please try again later.")

	client.manager.Vulnerabilities = nil
	result := query(`{ team(slug: "team") { workloads { nodes { name } } } }`, nil)
	if nodes := result.Data.Team.Workloads.Nodes; len(result.Errors) != 0 || len(nodes) != 1 || nodes[0].Name != "app" {
		t.Fatalf("expected workload inventory without v0s, got nodes %v and errors %s", nodes, result.Errors)
	}
}

func TestTeamWorkloadsUniqueOrderWithCoverageStatuses(t *testing.T) {
	fixtures := fstest.MapFS{}
	rows := []*protoapi.Workload{}
	for _, spec := range []struct {
		name, environment, label string
		status                   protoapi.ImageStatus
		count                    int64
		job                      bool
	}{
		{name: "a-pending", environment: "prod-gcp", label: "enabled"},
		{name: "b-high", environment: "prod-gcp", label: "enabled", status: protoapi.ImageStatus_IMAGE_STATUS_SCANNED, count: 9},
		{name: "c-failed", environment: "prod-gcp", label: "enabled", status: protoapi.ImageStatus_IMAGE_STATUS_FAILED},
		{name: "d-low", environment: "prod-gcp", label: "enabled", status: protoapi.ImageStatus_IMAGE_STATUS_SCANNED, count: 1},
		{name: "e-failed", environment: "prod-gcp", label: "enabled", status: protoapi.ImageStatus_IMAGE_STATUS_FAILED, job: true},
		{name: "f-no-sbom", environment: "prod-gcp", label: "enabled", status: protoapi.ImageStatus_IMAGE_STATUS_NO_SBOM},
		{name: "excluded-label", environment: "prod-gcp", label: "disabled", status: protoapi.ImageStatus_IMAGE_STATUS_FAILED},
		{name: "excluded-environment", environment: "dev", label: "enabled", status: protoapi.ImageStatus_IMAGE_STATUS_FAILED},
	} {
		version, kind := "nais.io/v1alpha1", "Application"
		if spec.job {
			version, kind = "nais.io/v1", "Naisjob"
		}
		fixtures[spec.environment+"/team/"+spec.name+".yaml"] = &fstest.MapFile{Data: fmt.Appendf(nil, `apiVersion: %s
kind: %s
metadata:
  name: %s
  namespace: team
  labels:
    apiserver-access: %s
spec:
  image: repo/%s:2
`, version, kind, spec.name, spec.label, spec.name)}
		rows = append(rows, &protoapi.Workload{
			Environment: spec.environment, Team: "team", Name: spec.name, ImageReference: "repo/" + spec.name + ":2",
			Image: &protoapi.Image{Status: spec.status},
			FindingCounts: &protoapi.WorkloadFindingCounts{
				FindingCount: spec.count, UniqueVulnerabilityCount: spec.count,
				SeverityCounts: &protoapi.VulnerabilitySeverityCounts{
					Critical: spec.count, High: spec.count, Medium: spec.count, Low: spec.count, Unknown: spec.count,
				},
			},
		})
		if spec.name == "a-pending" {
			rows[len(rows)-1].ImageReference = "repo/a-pending:1"
		}
	}
	client, query := newFindingSelectionQueryWithFixtures(t, fixtures)
	client.extraWorkloads = rows
	const text = `query($filter: TeamWorkloadsFilter, $order: WorkloadOrder, $first: Int, $after: Cursor, $last: Int, $before: Cursor) {
		team(slug: "team") {
			workloads(filter: $filter, orderBy: $order, first: $first, after: $after, last: $last, before: $before) {
				nodes { name }
				pageInfo { totalCount pageStart pageEnd hasNextPage hasPreviousPage startCursor endCursor }
				facets { vulnerabilityCoverage { totalWorkloads scanned pending noSbom failed unresolvedImage } }
			}
		}
	}`
	for _, field := range []string{
		"VULNERABILITY_UNIQUE_CRITICAL", "VULNERABILITY_UNIQUE_HIGH", "VULNERABILITY_UNIQUE_MEDIUM",
		"VULNERABILITY_UNIQUE_LOW", "VULNERABILITY_UNIQUE_UNKNOWN",
	} {
		for _, direction := range []string{"ASC", "DESC"} {
			scanned := []string{"d-low", "b-high"}
			if direction == "DESC" {
				scanned = []string{"b-high", "d-low"}
			}
			for _, tt := range []struct {
				name     string
				statuses []string
				names    []string
				coverage workload.VulnerabilityCoverageCounts
			}{
				{name: "unfiltered", names: append([]string{"a-pending", "c-failed", "e-failed", "f-no-sbom"}, scanned...), coverage: workload.VulnerabilityCoverageCounts{TotalWorkloads: 6, Scanned: 2, Pending: 1, Failed: 2, NoSbom: 1}},
				{name: "empty filter", statuses: []string{}, names: append([]string{"a-pending", "c-failed", "e-failed", "f-no-sbom"}, scanned...), coverage: workload.VulnerabilityCoverageCounts{TotalWorkloads: 6, Scanned: 2, Pending: 1, Failed: 2, NoSbom: 1}},
				{name: "failed", statuses: []string{"FAILED"}, names: []string{"c-failed", "e-failed"}, coverage: workload.VulnerabilityCoverageCounts{TotalWorkloads: 2, Failed: 2}},
				{name: "scanned", statuses: []string{"SCANNED"}, names: scanned, coverage: workload.VulnerabilityCoverageCounts{TotalWorkloads: 2, Scanned: 2}},
				{name: "multiple", statuses: []string{"SCANNED", "FAILED"}, names: append([]string{"c-failed", "e-failed"}, scanned...), coverage: workload.VulnerabilityCoverageCounts{TotalWorkloads: 4, Scanned: 2, Failed: 2}},
				{name: "pending", statuses: []string{"PENDING"}, names: []string{"a-pending"}, coverage: workload.VulnerabilityCoverageCounts{TotalWorkloads: 1, Pending: 1}},
				{name: "no sbom", statuses: []string{"NO_SBOM"}, names: []string{"f-no-sbom"}, coverage: workload.VulnerabilityCoverageCounts{TotalWorkloads: 1, NoSbom: 1}},
				{name: "no matches", statuses: []string{"UNRESOLVED_IMAGE"}, names: []string{}, coverage: workload.VulnerabilityCoverageCounts{}},
			} {
				t.Run(field+"/"+direction+"/"+tt.name, func(t *testing.T) {
					filter := map[string]any{
						"environments": []string{"prod-gcp"},
						"labels":       []map[string]string{{"key": "apiserver-access", "value": "enabled"}},
					}
					if tt.statuses != nil {
						filter["vulnerabilityCoverageStatuses"] = tt.statuses
					}
					variables := map[string]any{
						"filter": filter, "order": map[string]string{"field": field, "direction": direction}, "first": 1,
					}
					check := func(response findingSelectionResponse, want []string, start int, previous, next bool) teamWorkloadSelection {
						t.Helper()
						if len(response.Errors) > 0 {
							t.Fatalf("workloads failed: %s", response.Errors)
						}
						got := response.Data.Team.Workloads
						names := make([]string, len(got.Nodes))
						for i, node := range got.Nodes {
							names[i] = node.Name
						}
						if diff := cmp.Diff(want, names); diff != "" {
							t.Fatalf("workload order (-want +got):\n%s", diff)
						}
						if diff := cmp.Diff(tt.coverage, got.Facets.VulnerabilityCoverage); diff != "" {
							t.Errorf("full-selection coverage (-want +got):\n%s", diff)
						}
						end := 0
						if len(want) > 0 {
							end = start + len(want) - 1
							if got.PageInfo.StartCursor == "" || got.PageInfo.EndCursor == "" {
								t.Error("nonempty page has no cursors")
							}
						} else if got.PageInfo.StartCursor != "" || got.PageInfo.EndCursor != "" {
							t.Error("empty page has cursors")
						}
						info := got.PageInfo
						if info.TotalCount != len(tt.names) || info.PageStart != start || info.PageEnd != end ||
							info.HasPreviousPage != previous || info.HasNextPage != next {
							t.Errorf("incorrect page info: %+v", info)
						}
						return got
					}
					count := len(tt.names)
					start := min(1, count)
					first := check(query(text, variables), tt.names[:min(1, count)], start, false, count > 1)
					if count == 0 {
						return
					}
					variables["after"] = first.PageInfo.EndCursor
					variables["first"] = 20
					nextStart := 0
					if count > 1 {
						nextStart = 2
					}
					next := check(query(text, variables), tt.names[1:], nextStart, true, false)
					if count > 1 {
						if tt.name == "multiple" {
							filter["vulnerabilityCoverageStatuses"] = []string{"FAILED", "SCANNED", "FAILED"}
							check(query(text, variables), tt.names[1:], 2, true, false)
							filter["vulnerabilityCoverageStatuses"] = []string{"FAILED"}
							if got := query(text, variables); len(got.Errors) == 0 {
								t.Error("cursor accepted after changing status set")
							}
							filter["vulnerabilityCoverageStatuses"] = tt.statuses
						}
						delete(variables, "after")
						delete(variables, "first")
						variables["last"], variables["before"] = 20, next.PageInfo.StartCursor
						check(query(text, variables), tt.names[:1], 1, false, true)
						variables["last"], variables["before"] = 1, next.PageInfo.EndCursor
						check(query(text, variables), tt.names[count-2:count-1], count-1, count > 2, true)
						if tt.name == "multiple" {
							filter["vulnerabilityCoverageStatuses"] = []string{"FAILED", "SCANNED", "SCANNED"}
							check(query(text, variables), tt.names[count-2:count-1], count-1, count > 2, true)
							filter["vulnerabilityCoverageStatuses"] = []string{"SCANNED"}
							if got := query(text, variables); len(got.Errors) == 0 {
								t.Error("backward cursor accepted after changing status set")
							}
							filter["vulnerabilityCoverageStatuses"] = tt.statuses
						}
					}
					delete(variables, "first")
					delete(variables, "after")
					variables["last"], variables["before"] = 20, first.PageInfo.StartCursor
					check(query(text, variables), []string{}, 0, false, true)
				})
			}
		}
	}
}

func summarySelectionFixtures(perKind int) fstest.MapFS {
	fixtures := make(fstest.MapFS)
	var env strings.Builder
	for i := range 50 {
		fmt.Fprintf(&env, "    - name: CONFIG_%d\n      value: example-configuration-value-%d\n", i, i)
	}
	for _, environment := range []string{"dev", "prod"} {
		for _, team := range []string{"team", "other"} {
			for _, kind := range []struct{ apiVersion, kind string }{
				{"nais.io/v1alpha1", "Application"}, {"nais.io/v1", "Naisjob"},
			} {
				for i := range perKind {
					name := fmt.Sprintf("%s-%d", strings.ToLower(kind.kind), i)
					image, effectiveImage := "repo/app:spec", ""
					if i%2 == 0 {
						effectiveImage = "repo/app:effective"
					}
					if i == 2 {
						image, effectiveImage = "", ""
					}
					deletion := ""
					if i == 3 {
						deletion = "  deletionTimestamp: \"2026-01-01T00:00:00Z\"\n  finalizers: [example.com/cleanup]\n"
					}
					fixtures[fmt.Sprintf("%s/%s/%s.yaml", environment, team, name)] = &fstest.MapFile{Data: fmt.Appendf(nil, `apiVersion: %s
kind: %s
metadata:
  name: %s
  namespace: %s
%s  labels:
    component: backend
    version: "%d"
    team: hidden-team
    app.kubernetes.io/managed-by: console
spec:
  image: "%s"
  env:
%sstatus:
  effectiveImage: "%s"
`, kind.apiVersion, kind.kind, name, team, deletion, i%2, image, env.String(), effectiveImage)}
				}
			}
		}
	}
	return fixtures
}

func TestSummaryWorkloadSelectionMatchesFullSelection(t *testing.T) {
	c, _ := newFindingSelectionQueryWithFixtures(t, summarySelectionFixtures(4))
	type selectedWorkload struct {
		Image  string
		Labels []*model.ResourceLabel
	}
	view := func(items []workload.Workload) map[string]selectedWorkload {
		ret := make(map[string]selectedWorkload, len(items))
		for _, item := range items {
			key := fmt.Sprintf("%s/%s/%s/%s", item.GetEnvironmentName(), item.GetTeamSlug(), item.GetType(), item.GetName())
			ret[key] = selectedWorkload{Image: item.GetImageString(), Labels: item.GetLabels()}
		}
		if len(ret) != len(items) {
			t.Fatal("duplicate workload identity")
		}
		return ret
	}
	for _, tt := range []struct {
		name         string
		teams        []slug.Slug
		environments []string
		labels       []*model.LabelFilter
		wantCount    int
	}{
		{name: "both teams and kinds", teams: []slug.Slug{"team", "other"}, wantCount: 33},
		{name: "team and environment", teams: []slug.Slug{"team"}, environments: []string{"prod"}, wantCount: 8},
		{name: "label equality", teams: []slug.Slug{"team"}, labels: []*model.LabelFilter{{Key: "version", Value: new("0")}}, wantCount: 8},
		{name: "label existence", teams: []slug.Slug{"other"}, labels: []*model.LabelFilter{{Key: "component"}}, wantCount: 16},
		{name: "hidden label", teams: []slug.Slug{"team"}, labels: []*model.LabelFilter{{Key: "team"}}, wantCount: 0},
		{name: "empty teams", teams: []slug.Slug{}, wantCount: 0},
		{name: "missing environment", teams: []slug.Slug{"team"}, environments: []string{"missing"}, wantCount: 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			filter := &v0s.VulnerabilityWorkloadFilter{
				TeamScope:    &teamscope.TeamScopeInput{TeamSlugs: tt.teams},
				Environments: tt.environments, Labels: tt.labels,
			}
			full, err := selectVulnerabilityWorkloads(c.workloadContext, filter)
			if err != nil {
				t.Fatal(err)
			}
			projected, err := selectVulnerabilityWorkloadSelection(c.workloadContext, filter, true)
			if err != nil {
				t.Fatal(err)
			}
			if len(projected) != tt.wantCount {
				t.Errorf("selected %d workloads, want %d", len(projected), tt.wantCount)
			}
			if diff := cmp.Diff(view(full), view(projected)); diff != "" {
				t.Errorf("summary workload selection (-full +projected):\n%s", diff)
			}
			for _, item := range projected {
				switch w := item.(type) {
				case *application.Application:
					if len(w.Spec.Env) != 0 {
						t.Error("summary selection retained application environment configuration")
					}
				case *job.Job:
					if len(w.Spec.Env) != 0 {
						t.Error("summary selection retained job environment configuration")
					}
				}
			}
		})
	}
}

func TestSummaryOnlySelectionPreservesCoverageFiltersAndCursors(t *testing.T) {
	fixtures := make(fstest.MapFS)
	for _, w := range []struct {
		environment, team, name, image, effectiveImage string
		job                                            bool
	}{
		{"dev", "team", "app", "repo/app:old", "repo/app:2", false},
		{"dev", "team", "worker", "repo/job:old", "repo/job:new", true},
		{"dev", "team", "no-image", "", "", false},
		{"dev", "team", "absent", "repo/absent:1", "", true},
		{"dev", "team", "stale", "repo/stale:new", "", false},
		{"dev", "team", "unresolved", "repo/unresolved:1", "", false},
		{"prod", "team", "excluded", "repo/excluded:1", "", false},
		{"dev", "other", "outsider", "repo/outsider:1", "", false},
	} {
		apiVersion, kind := "nais.io/v1alpha1", "Application"
		if w.job {
			apiVersion, kind = "nais.io/v1", "Naisjob"
		}
		fixtures[fmt.Sprintf("%s/%s/%s.yaml", w.environment, w.team, w.name)] = &fstest.MapFile{Data: fmt.Appendf(nil, `apiVersion: %s
kind: %s
metadata:
  name: %s
  namespace: %s
  labels:
    component: backend
spec:
  image: "%s"
status:
  effectiveImage: "%s"
`, apiVersion, kind, w.name, w.team, w.image, w.effectiveImage)}
	}
	for _, live := range []bool{false, true} {
		t.Run(fmt.Sprintf("live=%t", live), func(t *testing.T) {
			c, query := newFindingSelectionQueryWithFixtures(t, fixtures)
			c.manager.LiveSelectionEnabled = live
			c.extraWorkloads = []*protoapi.Workload{
				{Environment: "dev", Team: "team", Name: "worker", ImageReference: "repo/job:new", Image: selectionImage()},
				{Environment: "dev", Team: "team", Name: "stale", ImageReference: "repo/stale:old", Image: selectionImage()},
				{Environment: "dev", Team: "team", Name: "unresolved", ImageReference: "repo/unresolved:1", ResolveError: "unresolved image"},
			}
			c.additionalSelection = []*protoapi.WorkloadRef{
				{Environment: "dev", Team: "team", Name: "absent"},
				{Environment: "dev", Team: "team", Name: "no-image"},
			}
			c.summaryCheck = func(req *protoapi.GetSummaryRequest) {
				t.Helper()
				wantFilter := &protoapi.FindingFilter{
					VulnerabilityIds: []string{"CVE-A"}, Package: "pkg:npm/example@1", PackageType: "npm",
					HasFix: true, OnlyKnownExploited: true,
					Severities: []protoapi.Severity{protoapi.Severity_SEVERITY_HIGH},
					Suppressed: protoapi.SuppressedFilter_SUPPRESSED_FILTER_ONLY,
				}
				if !proto.Equal(wantFilter, req.FindingFilter) {
					t.Errorf("summary filter changed: want %v, got %v", wantFilter, req.FindingFilter)
				}
				var names []string
				for _, ref := range req.GetWorkloadSelector().GetWorkloads() {
					names = append(names, ref.Name)
					if ref.Team != "team" || ref.Environment != "dev" {
						t.Errorf("summary escaped workload selection: %v", ref)
					}
				}
				if diff := cmp.Diff([]string{"app", "unresolved", "worker"}, names); diff != "" {
					t.Errorf("summary selector (-want +got):\n%s", diff)
				}
			}
			text := `query($after: Cursor, $rows: Boolean!) {
				selection: vulnerabilityFindings(first: 1, after: $after, filter: {
					teamScope: {teamSlugs: ["team"]}, environments: ["dev"],
					labels: [{key: "component", value: "backend"}],
					vulnerabilityIdentifiers: ["CVE-A"], package: "pkg:npm/example@1",
					packageType: "npm", onlyWithFix: true, onlyKnownExploited: true,
					severities: [HIGH], suppressed: ONLY
				}) {
					...Summary
					nodes @include(if: $rows) { vulnerabilityIdentifier }
					pageInfo @include(if: $rows) { endCursor }
				}
			}
			fragment Summary on VulnerabilityFindingConnection {
				summary {
					findingCount
					countsBySeverity { critical high medium low unknown }
					knownExploitedVulnerabilityCount knownExploitedWorkloadCount
					coverage { totalWorkloads scanned noSbom pending failed unresolvedImage }
				}
			}`
			mixed := query(text, map[string]any{"rows": true})
			if len(mixed.Errors) != 0 || mixed.Data.Selection.PageInfo.EndCursor == "" {
				t.Fatalf("mixed query failed: %+v", mixed)
			}
			for _, after := range []any{nil, mixed.Data.Selection.PageInfo.EndCursor} {
				aggregate := query(text, map[string]any{"rows": false, "after": after})
				if len(aggregate.Errors) != 0 {
					t.Fatalf("summary-only query failed: %s", aggregate.Errors)
				}
				if diff := cmp.Diff(mixed.Data.Selection.Summary, aggregate.Data.Selection.Summary); diff != "" {
					t.Errorf("summary changed (-mixed +summary-only):\n%s", diff)
				}
				want := workload.VulnerabilityCoverageCounts{TotalWorkloads: 6, Scanned: 2, Pending: 3, UnresolvedImage: 1}
				if diff := cmp.Diff(want, aggregate.Data.Selection.Summary.Coverage); diff != "" {
					t.Errorf("coverage (-want +got):\n%s", diff)
				}
			}
			if c.findings.Load() != 1 || c.summaries.Load() != 3 || c.workloads.Load() != 3 ||
				c.groups.Load() != 0 || c.counts.Load() != 0 || c.overviews.Load() != 0 {
				t.Fatalf("unexpected RPCs: findings=%d summaries=%d workloads=%d groups=%d counts=%d overviews=%d",
					c.findings.Load(), c.summaries.Load(), c.workloads.Load(), c.groups.Load(), c.counts.Load(), c.overviews.Load())
			}
		})
	}
}

func BenchmarkVulnerabilityWorkloadSelection(b *testing.B) {
	c, _ := newFindingSelectionQueryWithFixtures(b, summarySelectionFixtures(20))
	filter := &v0s.VulnerabilityWorkloadFilter{TeamScope: &teamscope.TeamScopeInput{TeamSlugs: []slug.Slug{"team", "other"}}}
	for _, tt := range []struct {
		name        string
		summaryOnly bool
	}{{"full", false}, {"summary_only", true}} {
		b.Run(tt.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				selected, err := selectVulnerabilityWorkloadSelection(c.workloadContext, filter, tt.summaryOnly)
				if err != nil {
					b.Fatal(err)
				}
				if len(selected) != 161 {
					b.Fatalf("selected %d workloads, want 161", len(selected))
				}
			}
		})
	}
}

func TestVulnerabilityQueryPhaseMetrics(t *testing.T) {
	summary := `summary {
		countsBySeverity { critical high medium low unknown }
		knownExploitedVulnerabilityCount knownExploitedWorkloadCount
		coverage { totalWorkloads scanned noSbom pending failed unresolvedImage }
	}`
	for _, tt := range []struct {
		name, fields, fragments string
		variables               map[string]any
		summaryOnly             bool
		findings                int32
		summaryError            error
	}{
		{name: "summary only", fields: summary, summaryOnly: true},
		{
			name:   "aliases fragments and directives",
			fields: `...Summary nodes @include(if: $include) { vulnerabilityIdentifier } __typename`,
			fragments: `fragment Summary on VulnerabilityFindingConnection {
				aggregate: summary { findingCount }
			}`,
			variables:   map[string]any{"include": false},
			summaryOnly: true,
		},
		{name: "summary and findings", fields: summary + ` nodes { vulnerabilityIdentifier }`, findings: 1},
		{
			name: "summary failure", fields: summary, summaryOnly: true,
			summaryError: status.Error(codes.Unavailable, "summary unavailable"),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			registry := prometheus.NewRegistry()
			exporter, err := otelprom.New(otelprom.WithRegisterer(registry), otelprom.WithoutScopeInfo())
			if err != nil {
				t.Fatal(err)
			}
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(exporter))
			t.Cleanup(func() {
				if err := provider.Shutdown(context.Background()); err != nil {
					t.Error(err)
				}
			})
			metrics, err := NewMetrics(provider.Meter("graph"))
			if err != nil {
				t.Fatal(err)
			}
			c, query := newFindingSelectionQueryWithActor(t, nil, findingSelectionActor{}, metrics)
			c.summaryError = tt.summaryError
			declaration := "query TenantV0sOverview"
			if tt.variables != nil {
				declaration += "($include: Boolean!)"
			}
			got := query(declaration+` {
				selection: vulnerabilityFindings(first: 1, filter: {teamScope: {teamSlugs: ["team"]}}) {
					`+tt.fields+`
				}
			} `+tt.fragments, tt.variables)
			if (len(got.Errors) > 0) != (tt.summaryError != nil) {
				t.Fatalf("unexpected GraphQL errors: %s", got.Errors)
			}
			if c.findings.Load() != tt.findings || c.summaries.Load() != 1 ||
				c.workloads.Load() != 1 || c.groups.Load() != 0 || c.counts.Load() != 0 || c.overviews.Load() != 0 {
				t.Fatalf("RPCs changed: findings=%d summaries=%d workloads=%d groups=%d counts=%d overviews=%d",
					c.findings.Load(), c.summaries.Load(), c.workloads.Load(), c.groups.Load(), c.counts.Load(), c.overviews.Load())
			}
			if tt.name == "summary only" {
				if diff := cmp.Diff(v0s.VulnerabilitySeverityCounts{High: 1}, got.Data.Selection.Summary.CountsBySeverity); diff != "" {
					t.Errorf("severity counts (-want +got):\n%s", diff)
				}
				if diff := cmp.Diff(workload.VulnerabilityCoverageCounts{TotalWorkloads: 1, Scanned: 1}, got.Data.Selection.Summary.Coverage); diff != "" {
					t.Errorf("coverage (-want +got):\n%s", diff)
				}
			}
			families, err := registry.Gather()
			if err != nil {
				t.Fatal(err)
			}
			phases := make(map[string]uint64)
			for _, family := range families {
				if family.GetName() != "gql_v0s_phase_duration_seconds" {
					continue
				}
				for _, point := range family.GetMetric() {
					labels := make(map[string]string)
					for _, label := range point.GetLabel() {
						labels[label.GetName()] = label.GetValue()
					}
					if labels["summary_only"] != fmt.Sprint(tt.summaryOnly) {
						t.Errorf("incorrect summary-only classification: %v", labels)
					}
					if len(labels) != 2 || labels["phase"] == "" {
						t.Errorf("unexpected metric labels: %v", labels)
					}
					if point.GetHistogram() == nil {
						t.Fatal("phase duration was not exported as a histogram")
					}
					phases[labels["phase"]] += point.GetHistogram().GetSampleCount()
				}
			}
			want := map[string]uint64{"workload_selection": 1, "connection_setup": 1, "reconciliation": 1, "summary": 1}
			if diff := cmp.Diff(want, phases); diff != "" {
				t.Errorf("phase observations (-want +got):\n%s", diff)
			}
		})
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

func scopedFindingQuery(scope, args, fields string) string {
	selection := `selection: vulnerabilityFindings`
	if args != "" {
		selection += `(` + args + `)`
	}
	selection += ` { ` + fields + ` }`
	switch scope {
	case "Query":
		return `query { selection: vulnerabilityFindings(filter: {teamScope: {teamSlugs: ["team"]}}, ` + args + `) { ` + fields + ` } }`
	case "Team":
		return `query { team(slug: "team") { ` + selection + ` } }`
	case "TeamEnvironment":
		return `query { team(slug: "team") { environment(name: "dev") { ` + selection + ` } } }`
	case "Application":
		return `query { team(slug: "team") { environment(name: "dev") { workload(name: "app") {
			... on Application { ` + selection + ` }
		} } } }`
	case "Job":
		return `query { team(slug: "team") { environment(name: "dev") { workload(name: "job") {
			... on Job { ` + selection + ` }
		} } } }`
	default:
		panic("unknown test scope")
	}
}

func (r findingSelectionResponse) scopedFields(scope string) findingSelectionFields {
	switch scope {
	case "Query":
		return r.Data.Selection
	case "Team":
		return r.Data.Team.Selection
	case "TeamEnvironment":
		return r.Data.Team.Environment.Selection
	default:
		return r.Data.Team.Environment.Workload.Selection
	}
}

func newScopedFindingSelectionQuery(t *testing.T, scope string) (*findingSelectionClient, func(string, map[string]any) findingSelectionResponse) {
	t.Helper()
	if scope != "Job" {
		return newFindingSelectionQuery(t)
	}
	c, query := newFindingSelectionQueryWithFixtures(t, fstest.MapFS{
		"dev/team/job.yaml": {Data: []byte(`apiVersion: nais.io/v1
kind: Naisjob
metadata:
  name: job
  namespace: team
spec:
  image: repo/app:2
`)},
	})
	c.extraWorkloads = []*protoapi.Workload{{
		Environment: "dev", Team: "team", Name: "job", ImageReference: "repo/app:2", Image: selectionImage(),
		FindingCounts: &protoapi.WorkloadFindingCounts{
			FindingCount: 1, UniqueVulnerabilityCount: 1,
			SeverityCounts: &protoapi.VulnerabilitySeverityCounts{High: 1},
		},
	}}
	return c, query
}

func TestScopedFindingSelectionsSkipIndependentPages(t *testing.T) {
	for _, scope := range []string{"Query", "Team", "TeamEnvironment", "Application", "Job"} {
		t.Run(scope, func(t *testing.T) {
			for _, fields := range []string{
				`summary { findingCount }`,
				`vulnerabilities(first: 1) { nodes { vulnerabilityIdentifier } pageInfo { totalCount } }`,
				`affectedWorkloads { nodes { name } pageInfo { totalCount } }`,
				`summary { findingCount }
				vulnerabilities(first: 1) { nodes { vulnerabilityIdentifier } pageInfo { totalCount } }
				affectedWorkloads { nodes { name } pageInfo { totalCount } }`,
			} {
				t.Run(fields, func(t *testing.T) {
					c, query := newScopedFindingSelectionQuery(t, scope)
					got := query(scopedFindingQuery(scope, "", fields), nil)
					if len(got.Errors) != 0 || c.findings.Load() != 0 {
						t.Fatalf("independent fields fetched findings or failed: RPCs=%d, response=%+v", c.findings.Load(), got)
					}
					selection := got.scopedFields(scope)
					if strings.Contains(fields, "summary") && (c.summaries.Load() != 1 || selection.Summary.FindingCount != 1) {
						t.Fatalf("summary changed: %+v", selection.Summary)
					}
					if strings.Contains(fields, "vulnerabilities") && (c.groups.Load() != 1 ||
						selection.Vulnerabilities.PageInfo.TotalCount != 2 || len(selection.Vulnerabilities.Nodes) != 1 ||
						selection.Vulnerabilities.Nodes[0].VulnerabilityIdentifier != "CVE-A") {
						t.Fatalf("CVE page changed: %+v", selection.Vulnerabilities)
					}
					if strings.Contains(fields, "affectedWorkloads") {
						expected := "app"
						if scope == "Job" {
							expected = "job"
						}
						affected := selection.AffectedWorkloads
						if affected.PageInfo.TotalCount != 1 || len(affected.Nodes) != 1 || affected.Nodes[0].Name != expected {
							t.Fatalf("affected workloads changed: %+v", affected)
						}
					}
				})
			}
		})
	}
}

func TestScopedFindingSelectionsKeepRequiredPages(t *testing.T) {
	for _, scope := range []string{"Query", "Team", "TeamEnvironment", "Application", "Job"} {
		t.Run(scope, func(t *testing.T) {
			c, query := newScopedFindingSelectionQuery(t, scope)
			got := query(scopedFindingQuery(scope, "first: 1", `
				nodes { vulnerabilityIdentifier }
				edges { node { vulnerabilityIdentifier } }
				pageInfo { totalCount }
				summary { findingCount }
				facets { packageTypes { value count } }
				other: facets { packageTypes { value count } }
			`), nil)
			if len(got.Errors) != 0 || c.findings.Load() != 1 {
				t.Fatalf("required page failed or loaded twice: RPCs=%d, response=%+v", c.findings.Load(), got)
			}
			selection := got.scopedFields(scope)
			if len(selection.Nodes) != 1 || selection.Nodes[0].VulnerabilityIdentifier != "CVE-A" ||
				selection.PageInfo.TotalCount != 1 || selection.Summary.FindingCount != 1 {
				t.Fatalf("findings/counts changed: %+v", selection)
			}
			packages := selection.Facets.PackageTypes
			if len(packages) != 1 || packages[0].Value != "npm" || packages[0].Count != 1 {
				t.Fatalf("package facets changed: %+v", packages)
			}
		})
	}
}

func TestScopedFindingSelectionsRespectDirectivesAndAliases(t *testing.T) {
	for _, scope := range []string{"Query", "Team", "TeamEnvironment", "Application", "Job"} {
		t.Run(scope, func(t *testing.T) {
			for _, include := range []bool{false, true} {
				c, query := newScopedFindingSelectionQuery(t, scope)
				text := scopedFindingQuery(scope, "", `
					groups: affectedWorkloads { nodes { name } }
					aggregate: summary { findingCount }
					...Findings @include(if: $include)
					... on VulnerabilityFindingConnection {
						nodes @skip(if: $skip) { vulnerabilityIdentifier }
					}
				`)
				text = strings.Replace(text, "query {", "query($include: Boolean!, $skip: Boolean!) {", 1)
				text += `fragment Findings on VulnerabilityFindingConnection {
					facets { packageTypes { value count } }
					edges { node { vulnerabilityIdentifier } }
					pageInfo { totalCount }
				}`
				got := query(text, map[string]any{"include": include, "skip": !include})
				want := int32(0)
				if include {
					want = 1
				}
				if len(got.Errors) != 0 || c.findings.Load() != want || c.summaries.Load() != 1 {
					t.Fatalf("directive include=%t: findings=%d, response=%+v", include, c.findings.Load(), got)
				}
			}
		})
	}
}

func TestCVEDetailsFetchOnlyNestedFindingPages(t *testing.T) {
	for _, scope := range []string{"Query", "Team"} {
		t.Run(scope, func(t *testing.T) {
			c, query := newScopedFindingSelectionQuery(t, "Job")
			got := query(scopedFindingQuery(scope, "", `
				summary { findingCount }
				affectedWorkloads {
					pageInfo { totalCount }
					nodes {
						name
						... on Application {
							selection: vulnerabilityFindings(first: 5) { nodes { vulnerabilityIdentifier } pageInfo { totalCount } }
						}
						... on Job {
							selection: vulnerabilityFindings(first: 5) { nodes { vulnerabilityIdentifier } pageInfo { totalCount } }
						}
					}
				}
			`), nil)
			if len(got.Errors) != 0 || c.findings.Load() != 2 {
				t.Fatalf("expected only the two nested finding pages, got %d: %+v", c.findings.Load(), got)
			}
			selection := got.scopedFields(scope)
			affected := selection.AffectedWorkloads
			if selection.Summary.FindingCount != 2 || affected.PageInfo.TotalCount != 2 || len(affected.Nodes) != 2 {
				t.Fatalf("CVE detail aggregates changed: %+v", selection)
			}
			for _, row := range affected.Nodes {
				if row.Selection == nil || len(row.Selection.Nodes) != 1 ||
					row.Selection.Nodes[0].VulnerabilityIdentifier != "CVE-A" || row.Selection.PageInfo.TotalCount != 1 {
					t.Fatalf("nested findings changed: %+v", row)
				}
			}
		})
	}
}

func TestCVEFilterFacetsDoNotFetchFindingPage(t *testing.T) {
	for _, scope := range []string{"Query", "Team", "TeamEnvironment", "Application"} {
		t.Run(scope, func(t *testing.T) {
			c, query := newScopedFindingSelectionQuery(t, scope)
			got := query(scopedFindingQuery(scope, "first: 1", `
				facets {
					assessmentStatus { assessed unassessed }
					severityOptions { high }
					countsBySeverity { high }
					fixAvailability { withFix withoutFix }
				}
			`), nil)
			if len(got.Errors) != 0 || c.findings.Load() != 0 {
				t.Fatalf("expected facets without a finding page, got %d calls: %+v", c.findings.Load(), got)
			}
			if c.overviews.Load() != 0 || c.counts.Load() == 0 {
				t.Fatalf("expected grouped counts and no workload overviews, got %d count calls and %d overview calls", c.counts.Load(), c.overviews.Load())
			}
		})
	}
}

func TestCVEFilterFacetsRequireAuthenticatedUser(t *testing.T) {
	c, query := newFindingSelectionQueryWithActor(t, nil, nil)
	for _, scope := range []string{"Query", "Team"} {
		got := query(scopedFindingQuery(scope, "first: 1", `facets { assessmentStatus { assessed } severityOptions { high } fixAvailability { withFix } }`), nil)
		if len(got.Errors) != 1 || c.workloads.Load() != 0 || c.findings.Load() != 0 {
			t.Fatalf("%s: expected denial without fetching workloads or findings: %+v", scope, got)
		}
	}
}

func TestCVEFilterFacetsIgnoreOnlyTheirOwnFilter(t *testing.T) {
	fixture := `apiVersion: nais.io/v1alpha1
kind: Application
metadata:
  name: app
  namespace: team
spec:
  image: repo/app:2
`
	c, query := newFindingSelectionQueryWithFixtures(t, fstest.MapFS{
		"staging/team/app.yaml": {Data: []byte(fixture)},
		"dev/team/stale.yaml":   {Data: []byte(strings.Replace(fixture, "name: app", "name: stale", 1))},
	})
	for _, row := range []struct{ environment, name, image string }{{"staging", "app", "repo/app:2"}, {"dev", "stale", "repo/app:1"}} {
		c.extraWorkloads = append(c.extraWorkloads, &protoapi.Workload{
			Environment: row.environment, Team: "team", Name: row.name, ImageReference: row.image, Image: selectionImage(),
			FindingCounts: &protoapi.WorkloadFindingCounts{SeverityCounts: &protoapi.VulnerabilitySeverityCounts{}},
		})
	}
	c.facetCount = func(w *protoapi.Workload, f *protoapi.FindingFilter) int64 {
		if diff := cmp.Diff([]string{"GHSA-test"}, f.GetVulnerabilityIds()); diff != "" {
			t.Errorf("alias filter changed (-want +got):\n%s", diff)
		}
		if f.GetPackageType() != "npm" || !f.GetHasFix() || len(f.GetSeverities()) != 1 || f.GetSeverities()[0] != protoapi.Severity_SEVERITY_HIGH {
			t.Errorf("other finding filters changed: %v", f)
		}
		switch f.GetSuppressed() {
		case protoapi.SuppressedFilter_SUPPRESSED_FILTER_ONLY:
			if w.Environment == "dev" {
				return 2
			}
			return 0
		case protoapi.SuppressedFilter_SUPPRESSED_FILTER_EXCLUDE:
			return 1
		case protoapi.SuppressedFilter_SUPPRESSED_FILTER_INCLUDE:
			return 3
		default:
			t.Errorf("unexpected suppressed filter: %v", f)
			return 0
		}
	}
	for _, scope := range []string{"Query", "Team"} {
		t.Run(scope, func(t *testing.T) {
			for _, tt := range []struct {
				mode     string
				envs     string
				wantEnvs []model.StringFacetItem
				want     v0s.VulnerabilityAssessmentCounts
			}{
				{"", `["dev"]`, []model.StringFacetItem{{Value: "dev", Count: 1}, {Value: "staging", Count: 1}}, v0s.VulnerabilityAssessmentCounts{Assessed: 2, Unassessed: 1}},
				{", suppressed: ONLY", `["dev"]`, []model.StringFacetItem{{Value: "dev", Count: 1}}, v0s.VulnerabilityAssessmentCounts{Assessed: 2, Unassessed: 1}},
				{", suppressed: INCLUDE", `["no-such-environment"]`, []model.StringFacetItem{{Value: "dev", Count: 1}, {Value: "staging", Count: 1}}, v0s.VulnerabilityAssessmentCounts{}},
			} {
				filter := `environments: ` + tt.envs + `, vulnerabilityIdentifiers: ["GHSA-test"], packageType: "npm", onlyWithFix: true, severities: [HIGH]` + tt.mode
				if scope == "Query" {
					filter += `, teamScope: {teamSlugs: ["team"]}`
				}
				fields := `selection: vulnerabilityFindings(first: 1, filter: {` + filter + `}) {
					facets {
						affectedWorkloadEnvironments { value count }
						assessmentStatus { assessed unassessed }
					}
				}`
				if scope == "Team" {
					fields = `team(slug: "team") {` + fields + `}`
				}
				got := query(`{`+fields+`}`, nil)
				if len(got.Errors) != 0 {
					t.Fatalf("unexpected GraphQL errors: %s", got.Errors)
				}
				facets := got.scopedFields(scope).Facets
				if diff := cmp.Diff(tt.wantEnvs, facets.AffectedWorkloadEnvironments); diff != "" {
					t.Errorf("%s %s environments (-want +got):\n%s", tt.mode, tt.envs, diff)
				}
				if diff := cmp.Diff(tt.want, facets.AssessmentStatus); diff != "" {
					t.Errorf("%s %s assessment counts (-want +got):\n%s", tt.mode, tt.envs, diff)
				}
			}
		})
	}
}

func TestScopedFindingSelectionsValidateUnusedParentPage(t *testing.T) {
	for _, scope := range []string{"Query", "Team", "TeamEnvironment", "Application", "Job"} {
		t.Run(scope, func(t *testing.T) {
			c, query := newScopedFindingSelectionQuery(t, scope)
			for _, args := range []string{"first: 0", "last: 1", `after: "invalid"`, `first: 1, before: "invalid"`} {
				got := query(scopedFindingQuery(scope, args, `summary { findingCount }`), nil)
				if len(got.Errors) == 0 || c.findings.Load() != 0 || c.summaries.Load() != 0 {
					t.Fatalf("unused parent arguments %q not validated: %+v", args, got)
				}
			}
			first := query(scopedFindingQuery(scope, "first: 1", `pageInfo { endCursor }`), nil)
			cursor := first.scopedFields(scope).PageInfo.EndCursor
			if len(first.Errors) != 0 || cursor == "" {
				t.Fatalf("failed to obtain a finding cursor: %+v", first)
			}
			text := strings.Replace(scopedFindingQuery(scope,
				`after: $after, orderBy: {field: IDENTIFIER, direction: DESC}`, `summary { findingCount }`),
				"query {", "query($after: Cursor) {", 1)
			got := query(text, map[string]any{"after": cursor})
			if len(got.Errors) == 0 || c.findings.Load() != 1 || c.summaries.Load() != 0 {
				t.Fatalf("unused parent binding was not validated: %+v", got)
			}
		})
	}
}

func TestIndependentFindingSelectionsKeepCurrentScopedInventory(t *testing.T) {
	fixtures := fstest.MapFS{
		"prod/team/prod-app.yaml": {Data: []byte(`apiVersion: nais.io/v1alpha1
kind: Application
metadata:
  name: prod-app
  namespace: team
spec:
  image: repo/app:2
`)},
		"dev/team/stale.yaml": {Data: []byte(`apiVersion: nais.io/v1alpha1
kind: Application
metadata:
  name: stale
  namespace: team
spec:
  image: repo/app:2
`)},
		"dev/other/outsider.yaml": {Data: []byte(`apiVersion: nais.io/v1alpha1
kind: Application
metadata:
  name: outsider
  namespace: other
spec:
  image: repo/app:2
`)},
	}
	for _, scope := range []string{"Query", "Team", "TeamEnvironment"} {
		t.Run(scope, func(t *testing.T) {
			c, query := newFindingSelectionQueryWithFixtures(t, fixtures)
			for _, ref := range []struct{ env, team, name, image string }{
				{"prod", "team", "prod-app", "repo/app:2"},
				{"dev", "team", "stale", "repo/app:1"},
				{"dev", "other", "outsider", "repo/app:2"},
			} {
				c.extraWorkloads = append(c.extraWorkloads, &protoapi.Workload{
					Environment: ref.env, Team: ref.team, Name: ref.name, ImageReference: ref.image, Image: selectionImage(),
					FindingCounts: &protoapi.WorkloadFindingCounts{
						FindingCount:   1,
						SeverityCounts: &protoapi.VulnerabilitySeverityCounts{High: 1},
					},
				})
			}
			text := scopedFindingQuery(scope, "", `
				summary { findingCount coverage { totalWorkloads scanned pending } }
				affectedWorkloads { nodes { name } pageInfo { totalCount } }
			`)
			switch scope {
			case "Query":
				text = strings.Replace(text, `teamSlugs: ["team"]}`, `teamSlugs: ["team"]}, environments: ["dev"]`, 1)
			case "Team":
				text = strings.Replace(text, `selection: vulnerabilityFindings`, `selection: vulnerabilityFindings(filter: {environments: ["dev"]})`, 1)
			}
			got := query(text, nil)
			selection := got.scopedFields(scope)
			if len(got.Errors) != 0 || c.findings.Load() != 0 || selection.Summary.FindingCount != 1 ||
				selection.Summary.Coverage.TotalWorkloads != 2 || selection.Summary.Coverage.Scanned != 1 ||
				selection.Summary.Coverage.Pending != 1 || len(selection.AffectedWorkloads.Nodes) != 1 ||
				selection.AffectedWorkloads.Nodes[0].Name != "app" {
				t.Fatalf("scope/image reconciliation changed: %+v", got)
			}
			empty := strings.ReplaceAll(text, `"dev"`, `"missing"`)
			got = query(empty, nil)
			selection = got.scopedFields(scope)
			if len(got.Errors) != 0 || c.findings.Load() != 0 || selection.Summary.FindingCount != 0 ||
				selection.Summary.Coverage.TotalWorkloads != 0 || len(selection.AffectedWorkloads.Nodes) != 0 ||
				selection.AffectedWorkloads.PageInfo.TotalCount != 0 {
				t.Fatalf("empty scoped selection leaked: %+v", got)
			}
		})
	}
}
