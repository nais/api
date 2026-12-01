package v0s

import (
	"context"
	"fmt"

	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/workload"
)

type VulnerabilityFindingFilterFacets struct {
	selected                  []workload.Workload
	filter                    *VulnerabilityFindingFilter
	selectWithoutEnvironments func(context.Context) ([]workload.Workload, error)
}

func (c *VulnerabilityFindingConnection) SetEnvironmentFacetSelection(selectWorkloads func(context.Context) ([]workload.Workload, error)) {
	c.filterFacets.selectWithoutEnvironments = selectWorkloads
}

func (f *VulnerabilityFindingFilterFacets) AffectedWorkloadEnvironments(ctx context.Context) ([]model.StringFacetItem, error) {
	selected := f.selected
	if f.selectWithoutEnvironments != nil {
		var err error
		selected, err = f.selectWithoutEnvironments(ctx)
		if err != nil {
			return nil, err
		}
	}
	byEnvironment := make(map[string]int)
	err := forEachMatchingWorkload(ctx, selected, f.filter, func(key workloadIdentity, _ int64) {
		byEnvironment[key.workload.environment]++
	})
	if err != nil {
		return nil, err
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

func (f *VulnerabilityFindingFilterFacets) AssessmentStatus(ctx context.Context) (*VulnerabilityAssessmentCounts, error) {
	filter := f.findingFilter()
	counts := &VulnerabilityAssessmentCounts{}
	for _, status := range []struct {
		filter SuppressedFilter
		count  *int64
	}{
		{SuppressedFilterOnly, &counts.Assessed},
		{SuppressedFilterExclude, &counts.Unassessed},
	} {
		filter.Suppressed = &status.filter
		count, err := f.countPackageFindings(ctx, &filter)
		if err != nil {
			return nil, err
		}
		*status.count = count
	}
	return counts, nil
}

func (f *VulnerabilityFindingFilterFacets) CountsBySeverity(ctx context.Context) (*VulnerabilitySeverityCounts, error) {
	filter := f.findingFilter()
	counts := &VulnerabilitySeverityCounts{}
	for _, bucket := range []struct {
		severity VulnerabilitySeverity
		count    *int64
	}{
		{VulnerabilitySeverityUnknown, &counts.Unknown},
		{VulnerabilitySeverityLow, &counts.Low},
		{VulnerabilitySeverityMedium, &counts.Medium},
		{VulnerabilitySeverityHigh, &counts.High},
		{VulnerabilitySeverityCritical, &counts.Critical},
	} {
		filter.Severities = []VulnerabilitySeverity{bucket.severity}
		count, err := f.countPackageFindings(ctx, &filter)
		if err != nil {
			return nil, err
		}
		*bucket.count = count
	}
	return counts, nil
}

type VulnerabilityFixAvailabilityCounts struct {
	WithFix, WithoutFix int64
}

func (f *VulnerabilityFindingFilterFacets) FixAvailability(ctx context.Context) (*VulnerabilityFixAvailabilityCounts, error) {
	filter := f.findingFilter()
	filter.OnlyWithFix = nil
	total, err := f.countPackageFindings(ctx, &filter)
	if err != nil {
		return nil, err
	}
	filter.OnlyWithFix = new(true)
	withFix, err := f.countPackageFindings(ctx, &filter)
	if err != nil {
		return nil, err
	}
	if withFix > total {
		return nil, fmt.Errorf("v0s returned more fixable findings than total findings")
	}
	return &VulnerabilityFixAvailabilityCounts{WithFix: withFix, WithoutFix: total - withFix}, nil
}

func (f *VulnerabilityFindingFilterFacets) findingFilter() VulnerabilityFindingFilter {
	if f.filter == nil {
		return VulnerabilityFindingFilter{}
	}
	return *f.filter
}

func (f *VulnerabilityFindingFilterFacets) countPackageFindings(ctx context.Context, filter *VulnerabilityFindingFilter) (int64, error) {
	var total int64
	err := forEachMatchingWorkload(ctx, f.selected, filter, func(_ workloadIdentity, count int64) {
		total += count
	})
	return total, err
}

func forEachMatchingWorkload(ctx context.Context, selected []workload.Workload, filter *VulnerabilityFindingFilter, visit func(workloadIdentity, int64)) error {
	if selected == nil {
		return fmt.Errorf("finding filter facets require an explicit API workload selection")
	}
	overviews, err := WorkloadOverviews(ctx, selected, filter)
	if err != nil {
		return err
	}
	seen := make(map[workloadIdentity]bool)
	for i, value := range overviews {
		key := overviewKey(selected[i], "").workloadIdentity
		if value.FindingCount > 0 && !seen[key] {
			seen[key] = true
			visit(key, value.FindingCount)
		}
	}
	return nil
}
