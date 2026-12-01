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
	var filter VulnerabilityFindingFilter
	if f.filter != nil {
		filter = *f.filter
	}
	counts := &VulnerabilityAssessmentCounts{}
	for _, status := range []struct {
		filter SuppressedFilter
		count  *int64
	}{
		{SuppressedFilterOnly, &counts.Assessed},
		{SuppressedFilterExclude, &counts.Unassessed},
	} {
		filter.Suppressed = &status.filter
		err := forEachMatchingWorkload(ctx, f.selected, &filter, func(_ workloadIdentity, count int64) {
			*status.count += count
		})
		if err != nil {
			return nil, err
		}
	}
	return counts, nil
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
