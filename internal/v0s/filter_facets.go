package v0s

import (
	"context"
	"fmt"
	"slices"

	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/workload"
	protoapi "github.com/nais/v0s/api/v0s/v1"
	"google.golang.org/protobuf/proto"
)

type VulnerabilityFindingFacets struct {
	PackageTypes              []model.StringFacetItem
	grouped                   *protoapi.FindingFilter
	countCurrent              func(context.Context, *protoapi.FindingFilter) (int64, error)
	selected                  []workload.Workload
	filter                    *VulnerabilityFindingFilter
	selectWithoutEnvironments func(context.Context) ([]workload.Workload, error)
}

func (c *VulnerabilityFindingConnection) SetEnvironmentFacetSelection(selectWorkloads func(context.Context) ([]workload.Workload, error)) {
	c.facets.selectWithoutEnvironments = selectWorkloads
}

func (f *VulnerabilityFindingFacets) CountsBySeverity(ctx context.Context) (*VulnerabilitySeverityCounts, error) {
	return f.countBySeverity(ctx, f.grouped)
}

func (f *VulnerabilityFindingFacets) countBySeverity(ctx context.Context, base *protoapi.FindingFilter) (*VulnerabilitySeverityCounts, error) {
	counts := &VulnerabilitySeverityCounts{}
	filter := proto.CloneOf(base)
	for _, bucket := range []struct {
		severity protoapi.Severity
		count    *int64
	}{
		{protoapi.Severity_SEVERITY_UNKNOWN, &counts.Unknown},
		{protoapi.Severity_SEVERITY_LOW, &counts.Low},
		{protoapi.Severity_SEVERITY_MEDIUM, &counts.Medium},
		{protoapi.Severity_SEVERITY_HIGH, &counts.High},
		{protoapi.Severity_SEVERITY_CRITICAL, &counts.Critical},
	} {
		if len(base.Severities) != 0 && !slices.Contains(base.Severities, bucket.severity) {
			continue
		}
		filter.Severities = []protoapi.Severity{bucket.severity}
		count, err := f.countCurrent(ctx, filter)
		if err != nil {
			return nil, err
		}
		*bucket.count = count
	}
	return counts, nil
}

func (f *VulnerabilityFindingFacets) FixableFindings(ctx context.Context) (int64, error) {
	filter := proto.CloneOf(f.grouped)
	filter.HasFix = true
	return f.countCurrent(ctx, filter)
}

func (f *VulnerabilityFindingFacets) KnownExploitedFindings(ctx context.Context) (int64, error) {
	filter := proto.CloneOf(f.grouped)
	filter.OnlyKnownExploited = true
	return f.countCurrent(ctx, filter)
}

func (f *VulnerabilityFindingFacets) AffectedWorkloadEnvironments(ctx context.Context) ([]model.StringFacetItem, error) {
	selected := f.selected
	if f.selectWithoutEnvironments != nil {
		var err error
		selected, err = f.selectWithoutEnvironments(ctx)
		if err != nil {
			return nil, err
		}
	}
	if selected == nil {
		return nil, fmt.Errorf("finding filter facets require an explicit API workload selection")
	}
	overviews, err := WorkloadOverviews(ctx, selected, f.filter)
	if err != nil {
		return nil, err
	}
	byEnvironment := make(map[string]int)
	seen := make(map[workloadIdentity]bool)
	for i, value := range overviews {
		key := overviewKey(selected[i], "").workloadIdentity
		if value.FindingCount > 0 && !seen[key] {
			seen[key] = true
			byEnvironment[key.workload.environment]++
		}
	}
	items := make([]model.StringFacetItem, 0, len(byEnvironment))
	for environment, count := range byEnvironment {
		items = append(items, model.StringFacetItem{Value: environment, Count: count})
	}
	model.SortStringFacetItems(items)
	return items, nil
}

type VulnerabilityAssessmentCounts struct {
	Assessed, Unassessed int64
}

func (f *VulnerabilityFindingFacets) AssessmentStatus(ctx context.Context) (*VulnerabilityAssessmentCounts, error) {
	filter := proto.CloneOf(f.grouped)
	counts := &VulnerabilityAssessmentCounts{}
	for _, status := range []struct {
		filter protoapi.SuppressedFilter
		count  *int64
	}{
		{protoapi.SuppressedFilter_SUPPRESSED_FILTER_ONLY, &counts.Assessed},
		{protoapi.SuppressedFilter_SUPPRESSED_FILTER_EXCLUDE, &counts.Unassessed},
	} {
		filter.Suppressed = status.filter
		count, err := f.countCurrent(ctx, filter)
		if err != nil {
			return nil, err
		}
		*status.count = count
	}
	return counts, nil
}

func (f *VulnerabilityFindingFacets) SeverityOptions(ctx context.Context) (*VulnerabilitySeverityCounts, error) {
	filter := proto.CloneOf(f.grouped)
	filter.Severities = nil
	return f.countBySeverity(ctx, filter)
}

type VulnerabilityFixAvailabilityCounts struct {
	WithFix, WithoutFix int64
}

func (f *VulnerabilityFindingFacets) FixAvailability(ctx context.Context) (*VulnerabilityFixAvailabilityCounts, error) {
	filter := proto.CloneOf(f.grouped)
	filter.HasFix = false
	total, err := f.countCurrent(ctx, filter)
	if err != nil {
		return nil, err
	}
	filter.HasFix = true
	withFix, err := f.countCurrent(ctx, filter)
	if err != nil {
		return nil, err
	}
	if withFix > total {
		return nil, fmt.Errorf("v0s returned more fixable findings than total findings")
	}
	return &VulnerabilityFixAvailabilityCounts{WithFix: withFix, WithoutFix: total - withFix}, nil
}
