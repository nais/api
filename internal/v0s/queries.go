package v0s

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/workload"
	protoapi "github.com/nais/v0s/api/v0s/v1"
	"google.golang.org/protobuf/proto"
)

func requireRead(ctx context.Context) error {
	actor := authz.ActorFromContext(ctx)
	if actor == nil || actor.User == nil {
		return apierror.ErrForbidden
	}
	return nil
}

func (s Scope) selection() scope {
	return scope{team: s.Team.String(), environment: s.Environment, workload: s.Workload}
}

func WorkloadScope(w workload.Workload) Scope {
	return Scope{
		Team: w.GetTeamSlug(), Environment: w.GetEnvironmentName(), Workload: w.GetName(),
	}
}

func findingFilter(s scope, input *VulnerabilityFindingFilter) (*protoapi.FindingFilter, error) {
	f := &protoapi.FindingFilter{
		Team: s.team, Environment: s.environment, Workload: s.workload,
		Suppressed: protoapi.SuppressedFilter_SUPPRESSED_FILTER_EXCLUDE,
	}
	if input == nil {
		return f, nil
	}
	for _, id := range input.VulnerabilityIdentifiers {
		if strings.TrimSpace(id) == "" {
			return nil, apierror.Errorf("vulnerabilityIdentifiers cannot contain empty values")
		}
	}
	f.VulnerabilityIds = slices.Clone(input.VulnerabilityIdentifiers)
	slices.Sort(f.VulnerabilityIds)
	f.VulnerabilityIds = slices.Compact(f.VulnerabilityIds)
	if input.Package != nil {
		if strings.TrimSpace(*input.Package) == "" {
			return nil, apierror.Errorf("package cannot be empty")
		}
		f.Package = *input.Package
	}
	if input.PackageType != nil {
		if strings.TrimSpace(*input.PackageType) == "" {
			return nil, apierror.Errorf("packageType cannot be empty")
		}
		f.PackageType = strings.ToLower(*input.PackageType)
	}
	if input.OnlyWithFix != nil {
		f.HasFix = *input.OnlyWithFix
	}
	if input.OnlyKnownExploited != nil {
		f.OnlyKnownExploited = *input.OnlyKnownExploited
	}
	if input.Suppressed != nil {
		switch *input.Suppressed {
		case SuppressedFilterExclude:
		case SuppressedFilterInclude:
			f.Suppressed = protoapi.SuppressedFilter_SUPPRESSED_FILTER_INCLUDE
		case SuppressedFilterOnly:
			f.Suppressed = protoapi.SuppressedFilter_SUPPRESSED_FILTER_ONLY
		default:
			return nil, apierror.Errorf("invalid suppressed filter")
		}
	}
	for _, value := range input.Severities {
		number, ok := protoapi.Severity_value["SEVERITY_"+string(value)]
		if !ok || number == 0 {
			return nil, apierror.Errorf("invalid severity")
		}
		f.Severities = append(f.Severities, protoapi.Severity(number))
	}
	slices.Sort(f.Severities)
	f.Severities = slices.Compact(f.Severities)
	return f, nil
}

func findingOrder(input *VulnerabilityFindingOrder) (*protoapi.FindingOrderBy, error) {
	if input == nil {
		return nil, nil
	}
	order := &protoapi.FindingOrderBy{}
	switch input.Field {
	case VulnerabilityFindingOrderFieldSeverity:
		order.Field = protoapi.FindingOrderBy_FIELD_SEVERITY
	case VulnerabilityFindingOrderFieldIdentifier:
		order.Field = protoapi.FindingOrderBy_FIELD_VULNERABILITY_ID
	default:
		return nil, apierror.Errorf("invalid finding order field")
	}
	switch input.Direction {
	case model.OrderDirectionAsc:
		order.Direction = protoapi.FindingOrderBy_DIRECTION_ASC
	case model.OrderDirectionDesc:
		order.Direction = protoapi.FindingOrderBy_DIRECTION_DESC
	default:
		return nil, apierror.Errorf("invalid finding order direction")
	}
	return order, nil
}

func findingWorkloadSelector(current map[workloadKey]*protoapi.Workload) *protoapi.WorkloadSelector {
	resolved := make(map[workloadKey]*protoapi.Workload)
	for key, w := range current {
		if w.GetImage() != nil {
			resolved[key] = w
		}
	}
	return workloadSelector(resolved)
}

func workloadSelector(current map[workloadKey]*protoapi.Workload) *protoapi.WorkloadSelector {
	selector := &protoapi.WorkloadSelector{Workloads: make([]*protoapi.WorkloadRef, 0, len(current))}
	for key := range current {
		selector.Workloads = append(selector.Workloads, &protoapi.WorkloadRef{
			Environment: key.environment, Team: key.team, Name: key.name,
		})
	}
	slices.SortFunc(selector.Workloads, func(a, b *protoapi.WorkloadRef) int {
		return cmp.Or(cmp.Compare(a.Environment, b.Environment), cmp.Compare(a.Team, b.Team), cmp.Compare(a.Name, b.Name))
	})
	return selector
}

func Findings(ctx context.Context, input Scope, filter *VulnerabilityFindingFilter, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor, orderBy *VulnerabilityFindingOrder) (*VulnerabilityFindingConnection, error) {
	return findings(ctx, input, nil, nil, filter, first, after, last, before, orderBy, true)
}

func FindingsForWorkloads(ctx context.Context, input Scope, selected []workload.Workload, filter *VulnerabilityFindingFilter, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor, orderBy *VulnerabilityFindingOrder) (*VulnerabilityFindingConnection, error) {
	return FindingsForSelection(ctx, input, selected, nil, filter, first, after, last, before, orderBy, true)
}

func FindingsForSelection(ctx context.Context, input Scope, selected []workload.Workload, workloadFilter *VulnerabilityWorkloadFilter, filter *VulnerabilityFindingFilter, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor, orderBy *VulnerabilityFindingOrder, includePage bool) (*VulnerabilityFindingConnection, error) {
	if selected == nil {
		selected = []workload.Workload{}
	}
	return findings(ctx, input, selected, workloadFilter, filter, first, after, last, before, orderBy, includePage)
}

func findings(ctx context.Context, input Scope, selected []workload.Workload, workloadFilter *VulnerabilityWorkloadFilter, filter *VulnerabilityFindingFilter, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor, orderBy *VulnerabilityFindingOrder, includePage bool) (*VulnerabilityFindingConnection, error) {
	if err := requireRead(ctx); err != nil {
		return nil, err
	}
	s := input.selection()
	f, err := findingFilter(s, filter)
	if err != nil {
		return nil, err
	}
	order, err := findingOrder(orderBy)
	if err != nil {
		return nil, err
	}
	l, err := fromContext(ctx)
	if err != nil {
		return nil, err
	}
	var current map[workloadKey]*protoapi.Workload
	if selected != nil {
		keys := make([]workloadKey, len(selected))
		for i, w := range selected {
			key := workloadKey{w.GetEnvironmentName(), w.GetTeamSlug().String(), w.GetName()}
			if !s.matches(key) {
				return nil, apierror.Errorf("Selected workload is outside the vulnerability scope")
			}
			keys[i] = key
		}
		current = make(map[workloadKey]*protoapi.Workload)
		if len(keys) > 0 {
			rows, err := l.selectedWorkloads.LoadAll(ctx, keys)
			if err != nil {
				return nil, err
			}
			for i, w := range selected {
				if row := rows[i]; row != nil && w.GetImageString() != "" && row.GetImageReference() == w.GetImageString() {
					current[keys[i]] = row
				}
			}
		}
	} else {
		current, err = l.currentWorkloads(ctx, s)
		if err != nil {
			return nil, err
		}
	}
	request := &protoapi.ListFindingsRequest{Filter: f, OrderBy: order, WorkloadSelector: findingWorkloadSelector(current)}
	data, err := proto.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("encode v0s finding selection: %w", err)
	}
	binding := ""
	if selected != nil {
		binding, err = workloadSelectionBinding(ctx, selected, workloadFilter)
		if err != nil {
			return nil, err
		}
	}
	selection := selectionKey("findings", binding+string(data))
	liveKey := ""
	if l.manager.LiveSelectionEnabled {
		liveKey, err = logicalWorkloadSelectionKey(ctx, input, workloadFilter)
		if err != nil {
			return nil, err
		}
		request.WorkloadSelectionKey = &liveKey
		selection, err = liveSelectionBinding("findings", liveKey, f, order)
		if err != nil {
			return nil, err
		}
	}
	p, err := parseSelectionPage(first, after, last, before, selection, l.manager.LiveSelectionEnabled)
	if err != nil {
		return nil, err
	}
	var packageTypes []*protoapi.PackageTypeCount
	var edges []pagination.Edge[*protoapi.Finding]
	var info pagination.PageInfo
	if includePage {
		edges, info, err = readPage(ctx, p,
			func(ctx context.Context, size int32, token string, direction protoapi.PageDirection) ([]*protoapi.Finding, []string, *protoapi.PageInfo, error) {
				request.PageSize, request.PageToken = size, token
				request.PageDirection = direction
				resp, err := l.manager.Vulnerabilities.ListFindings(ctx, request)
				if err != nil {
					return nil, nil, nil, backendError("list v0s findings", err)
				}
				packageTypes = resp.GetPackageTypeCounts()
				return resp.GetFindings(), resp.GetCursors(), resp.GetPageInfo(), nil
			}, func(f *protoapi.Finding) bool {
				w := f.GetWorkload()
				active := current[workloadKey{w.GetEnvironment(), w.GetTeam(), w.GetName()}]
				return active.GetImage() != nil && f.GetImage() != nil &&
					active.GetImage().GetName() == f.GetImage().GetName() &&
					active.GetImage().GetDigest() == f.GetImage().GetDigest()
			})
		if err != nil {
			return nil, err
		}
	}
	grouped := proto.Clone(f).(*protoapi.FindingFilter)
	grouped.Workload = ""
	info.CountLoader = func(ctx context.Context) (int, error) {
		count, err := l.countCurrent(ctx, grouped, current)
		return int(count), err
	}
	result := &VulnerabilityFindingConnection{
		Connection: pagination.Connection[*VulnerabilityFinding]{Edges: make([]VulnerabilityFindingEdge, 0, len(edges)), PageInfo: info},
		loadFacets: func(ctx context.Context) (*VulnerabilityFindingFacets, error) {
			return findingFacets(ctx, l, grouped, current, packageTypes)
		},
		filterFacets: VulnerabilityFindingFilterFacets{selected: selected, filter: filter},
		loadVulnerabilities: func(ctx context.Context, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor, orderBy *VulnerabilityOverviewOrder) (*VulnerabilityOverviewConnection, error) {
			return vulnerabilityOverviews(ctx, l, f, request.WorkloadSelector, binding, liveKey, first, after, last, before, orderBy)
		},
		loadSummary: func(ctx context.Context) (*VulnerabilitySelectionSummary, error) {
			return selectionSummary(ctx, l, s, f, current, selected)
		},
		loadAffectedWorkloads: func(ctx context.Context, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*workload.WorkloadConnection, error) {
			if selected == nil {
				return nil, fmt.Errorf("affected workloads require an explicit API workload selection")
			}
			return affectedWorkloads(ctx, input, selected, current, filter, binding, first, after, last, before)
		},
	}
	for _, edge := range edges {
		value, err := finding(edge.Node)
		if err != nil {
			return nil, err
		}
		result.Edges = append(result.Edges, VulnerabilityFindingEdge{Node: value, Cursor: edge.Cursor})
	}
	return result, nil
}

func findingFacets(ctx context.Context, l *loaders, f *protoapi.FindingFilter, current map[workloadKey]*protoapi.Workload, packageTypes []*protoapi.PackageTypeCount) (*VulnerabilityFindingFacets, error) {
	// Grouped counts can be reused across workload fields in a team/environment.
	// Reconciliation discards buckets for removed workloads and obsolete images.
	filters := make([]*protoapi.FindingFilter, 0, 7)
	for _, sev := range []protoapi.Severity{
		protoapi.Severity_SEVERITY_UNKNOWN, protoapi.Severity_SEVERITY_LOW, protoapi.Severity_SEVERITY_MEDIUM,
		protoapi.Severity_SEVERITY_HIGH, protoapi.Severity_SEVERITY_CRITICAL,
	} {
		clone := proto.Clone(f).(*protoapi.FindingFilter)
		if len(f.Severities) == 0 || slices.Contains(f.Severities, sev) {
			clone.Severities = []protoapi.Severity{sev}
		} else {
			filters = append(filters, nil)
			continue
		}
		filters = append(filters, clone)
	}
	fixed := proto.Clone(f).(*protoapi.FindingFilter)
	fixed.HasFix = true
	known := proto.Clone(f).(*protoapi.FindingFilter)
	known.OnlyKnownExploited = true
	filters = append(filters, fixed, known)
	counts := make([]int64, len(filters))
	for i, filter := range filters {
		if filter == nil {
			continue
		}
		count, err := l.countCurrent(ctx, filter, current)
		if err != nil {
			return nil, err
		}
		counts[i] = count
	}
	packages := make([]model.StringFacetItem, 0, len(packageTypes))
	for _, item := range packageTypes {
		packages = append(packages, model.StringFacetItem{Value: item.GetValue(), Count: int(item.GetCount())})
	}
	model.SortStringFacetItems(packages)
	return &VulnerabilityFindingFacets{
		CountsBySeverity: &VulnerabilitySeverityCounts{
			Unknown: counts[0], Low: counts[1], Medium: counts[2], High: counts[3], Critical: counts[4],
		},
		FixableFindings: counts[5], KnownExploitedFindings: counts[6],
		PackageTypes: packages,
	}, nil
}

func WorkloadCoverageStatuses(ctx context.Context, team Scope, workloads []workload.Workload) ([]VulnerabilityCoverageStatus, error) {
	if err := requireRead(ctx); err != nil {
		return nil, err
	}
	l, err := fromContext(ctx)
	if err != nil {
		return nil, err
	}
	current, err := l.currentWorkloads(ctx, team.selection())
	if err != nil {
		return nil, err
	}
	result := make([]VulnerabilityCoverageStatus, len(workloads))
	for i, w := range workloads {
		key := workloadKey{w.GetEnvironmentName(), w.GetTeamSlug().String(), w.GetName()}
		value, err := coverage(current[key])
		if err != nil {
			return nil, err
		}
		result[i] = value.Status
	}
	return result, nil
}

func WorkloadCoverage(ctx context.Context, w workload.Workload) (*VulnerabilityCoverage, error) {
	if err := requireRead(ctx); err != nil {
		return nil, err
	}
	s := WorkloadScope(w).selection()
	l, err := fromContext(ctx)
	if err != nil {
		return nil, err
	}
	current, err := l.currentWorkloads(ctx, s)
	if err != nil {
		return nil, err
	}
	return coverage(current[workloadKey{s.environment, s.team, s.workload}])
}

func VulnerabilityByIdentifier(ctx context.Context, identifier string) (*Vulnerability, error) {
	if err := requireRead(ctx); err != nil {
		return nil, err
	}
	if strings.TrimSpace(identifier) == "" {
		return nil, apierror.Errorf("identifier cannot be empty")
	}
	l, err := fromContext(ctx)
	if err != nil {
		return nil, err
	}
	return l.advisories.Load(ctx, identifier)
}

func Suppressions(ctx context.Context, input Scope, filter *VulnerabilitySuppressionFilter, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*VulnerabilitySuppressionConnection, error) {
	if err := requireRead(ctx); err != nil {
		return nil, err
	}
	s := input.selection()
	l, err := fromContext(ctx)
	if err != nil {
		return nil, err
	}
	req := &protoapi.ListSuppressionsRequest{Team: s.team, Environment: s.environment, Workload: s.workload}
	if filter != nil {
		if filter.VulnerabilityIdentifier != nil {
			if strings.TrimSpace(*filter.VulnerabilityIdentifier) == "" {
				return nil, apierror.Errorf("vulnerabilityIdentifier cannot be empty")
			}
			req.VulnerabilityId = *filter.VulnerabilityIdentifier
		}
		if filter.ImageName != nil {
			if strings.TrimSpace(*filter.ImageName) == "" {
				return nil, apierror.Errorf("imageName cannot be empty")
			}
			req.ImageName = *filter.ImageName
		}
	}
	data, err := proto.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("encode v0s suppression filter: %w", err)
	}
	p, err := parsePage(first, after, last, before, selectionKey("suppressions", string(data)))
	if err != nil {
		return nil, err
	}
	inventory, err := l.inventory.Load(ctx, struct{}{})
	if err != nil {
		return nil, err
	}
	edges, info, err := readPage(ctx, p,
		func(ctx context.Context, size int32, token string, direction protoapi.PageDirection) ([]*protoapi.Suppression, []string, *protoapi.PageInfo, error) {
			req.PageSize, req.PageToken = size, token
			req.PageDirection = direction
			resp, err := l.manager.Suppressions.ListSuppressions(ctx, req)
			if err != nil {
				return nil, nil, nil, backendError("list v0s suppressions", err)
			}
			return resp.GetSuppressions(), resp.GetCursors(), resp.GetPageInfo(), nil
		}, func(item *protoapi.Suppression) bool { return suppressionInInventory(inventory, item) })
	if err != nil {
		return nil, err
	}
	info.CountLoader = func(ctx context.Context) (int, error) {
		return l.suppressionCounts.Load(ctx, string(data))
	}
	result := &VulnerabilitySuppressionConnection{Edges: make([]VulnerabilitySuppressionEdge, 0, len(edges)), PageInfo: info}
	for _, edge := range edges {
		value, err := suppression(edge.Node)
		if err != nil {
			return nil, err
		}
		result.Edges = append(result.Edges, VulnerabilitySuppressionEdge{Node: value, Cursor: edge.Cursor})
	}
	return result, nil
}
