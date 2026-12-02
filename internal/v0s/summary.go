package v0s

import (
	"context"
	"fmt"
	"iter"
	"maps"
	"slices"
	"time"

	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/workload"
	protoapi "github.com/nais/v0s/api/v0s/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func selectionSummary(ctx context.Context, l *loaders, s scope, filter *protoapi.FindingFilter, current map[workloadKey]*protoapi.Workload, selected []workload.Workload) (*VulnerabilitySelectionSummary, error) {
	if err := requireRead(ctx); err != nil {
		return nil, err
	}
	var total int64
	if selected == nil {
		inventory, err := l.inventory.Load(ctx, struct{}{})
		if err != nil {
			return nil, err
		}
		for key := range inventory {
			if s.matches(key) {
				total++
			}
		}
	}
	f := proto.Clone(filter).(*protoapi.FindingFilter)
	f.Team, f.Environment, f.Workload = "", "", ""
	req := &protoapi.GetSummaryRequest{
		Team: s.team, Environment: s.environment, Workload: s.workload,
		FindingFilter: f, WorkloadSelector: workloadSelector(current),
	}
	if selected != nil && s.team != "" && s.environment == "" && s.workload == "" && proto.Equal(f, defaultTeamSummaryFilter()) {
		key, err := teamSummaryCacheKey(s.team, req.WorkloadSelector)
		if err != nil {
			return nil, err
		}
		if resp, ok := l.teamSummaries.Load(key); ok {
			return convertSelectionSummary(resp.(*protoapi.GetSummaryResponse), current, selected, total)
		}
	}
	resp, err := l.manager.Vulnerabilities.GetSummary(ctx, req)
	if err != nil {
		return nil, backendError("get v0s vulnerability summary", err)
	}
	return convertSelectionSummary(resp, current, selected, total)
}

func defaultTeamSummaryFilter() *protoapi.FindingFilter {
	return &protoapi.FindingFilter{Suppressed: protoapi.SuppressedFilter_SUPPRESSED_FILTER_EXCLUDE}
}

func teamSummaryCacheKey(team string, selector *protoapi.WorkloadSelector) (string, error) {
	data, err := proto.Marshal(selector)
	if err != nil {
		return "", fmt.Errorf("encode v0s team workload selection: %w", err)
	}
	return team + "\x00" + string(data), nil
}

func BatchTeamSummaries(ctx context.Context, selections map[slug.Slug][]workload.Workload) (map[slug.Slug]*VulnerabilitySelectionSummary, error) {
	if err := requireRead(ctx); err != nil {
		return nil, err
	}
	l, err := fromContext(ctx)
	if err != nil {
		return nil, err
	}
	result := make(map[slug.Slug]*VulnerabilitySelectionSummary, len(selections))
	pending := make(map[string]*protoapi.GetSummaryResponse, len(selections))
	teams := slices.Sorted(maps.Keys(selections))
	for batch := range slices.Chunk(teams, 100) {
		req := &protoapi.BatchGetTeamSummariesRequest{FindingFilter: defaultTeamSummaryFilter()}
		var selected []workload.Workload
		for _, team := range batch {
			req.Teams = append(req.Teams, team.String())
			for _, item := range selections[team] {
				if item.GetTeamSlug() != team {
					return nil, fmt.Errorf("selected workload is outside team %s", team)
				}
				selected = append(selected, item)
			}
		}
		current, err := l.reconcileSelectedWorkloads(ctx, scope{}, selected)
		if err != nil {
			return nil, err
		}
		req.WorkloadSelector = workloadSelector(current)
		byTeam := make(map[slug.Slug]map[workloadKey]*protoapi.Workload, len(batch))
		for key, row := range current {
			team := slug.Slug(key.team)
			if byTeam[team] == nil {
				byTeam[team] = make(map[workloadKey]*protoapi.Workload)
			}
			byTeam[team][key] = row
		}
		batchCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		resp, err := l.manager.Vulnerabilities.BatchGetTeamSummaries(batchCtx, req)
		cancel()
		if status.Code(err) == codes.Unimplemented {
			return nil, apierror.Errorf("Team security sorting is unavailable: the vulnerability service does not support batch team summaries")
		}
		if err != nil {
			return nil, backendError("get v0s batch team summaries", err)
		}
		if len(resp.GetSummaries()) != len(batch) {
			return nil, fmt.Errorf("v0s returned an unexpected number of team summaries")
		}
		for i, row := range resp.GetSummaries() {
			team := batch[i]
			if row.GetTeam() != team.String() {
				return nil, fmt.Errorf("v0s returned an unexpected team summary for %q", row.GetTeam())
			}
			items := selections[team]
			if items == nil {
				items = []workload.Workload{}
			}
			summary, err := convertSelectionSummary(row.GetSummary(), byTeam[team], items, 0)
			if err != nil {
				return nil, fmt.Errorf("v0s summary for %s: %w", team, err)
			}
			key, err := teamSummaryCacheKey(team.String(), workloadSelector(byTeam[team]))
			if err != nil {
				return nil, err
			}
			pending[key] = row.GetSummary()
			result[team] = summary
		}
	}
	for key, summary := range pending {
		l.teamSummaries.Store(key, summary)
	}
	return result, nil
}

func convertSelectionSummary(resp *protoapi.GetSummaryResponse, current map[workloadKey]*protoapi.Workload, selected []workload.Workload, total int64) (*VulnerabilitySelectionSummary, error) {
	if resp == nil || resp.GetSeverityCounts() == nil || resp.GetCoverage() == nil {
		return nil, fmt.Errorf("v0s vulnerability summary is missing counts or coverage")
	}
	c := resp.GetCoverage()
	if c.GetTotalWorkloadCount() != int64(len(current)) ||
		c.GetScannedCount()+c.GetPendingCount()+c.GetNoSbomCount()+c.GetFailedCount()+c.GetUnresolvedImageCount() != c.GetTotalWorkloadCount() {
		return nil, fmt.Errorf("v0s vulnerability summary coverage changed; retry the request")
	}
	coverageCounts := &workload.VulnerabilityCoverageCounts{
		TotalWorkloads: int(total), Scanned: int(c.GetScannedCount()),
		Pending: int(c.GetPendingCount() + total - c.GetTotalWorkloadCount()),
		NoSbom:  int(c.GetNoSbomCount()), Failed: int(c.GetFailedCount()), UnresolvedImage: int(c.GetUnresolvedImageCount()),
	}
	if selected != nil {
		counts, err := selectedWorkloadCoverage(selected, current)
		if err != nil {
			return nil, err
		}
		coverageCounts = counts
	}
	severities := resp.GetSeverityCounts()
	return &VulnerabilitySelectionSummary{
		FindingCount: resp.GetFindingCount(), UniqueVulnerabilityCount: resp.GetUniqueVulnerabilityCount(),
		AffectedWorkloadCount:            resp.GetAffectedWorkloadCount(),
		KnownExploitedVulnerabilityCount: resp.GetUniqueKevVulnerabilityCount(),
		KnownExploitedWorkloadCount:      resp.GetKevAffectedWorkloadCount(),
		CountsBySeverity: &VulnerabilitySeverityCounts{
			Critical: severities.GetCritical(), High: severities.GetHigh(), Medium: severities.GetMedium(),
			Low: severities.GetLow(), Unknown: severities.GetUnknown(),
		},
		Coverage: coverageCounts,
	}, nil
}

func TeamWorkloadTotals(ctx context.Context, selections map[slug.Slug][]workload.Workload) (map[slug.Slug]int, error) {
	if err := requireRead(ctx); err != nil {
		return nil, err
	}
	totals := make(map[slug.Slug]int, len(selections))
	for team, items := range selections {
		total := 0
		for range uniqueSummaryWorkloads(items) {
			total++
		}
		totals[team] = total
	}
	return totals, nil
}

func uniqueSummaryWorkloads(selected []workload.Workload) iter.Seq[workloadOverviewKey] {
	return func(yield func(workloadOverviewKey) bool) {
		seen := make(map[workloadIdentity]bool, len(selected))
		for _, item := range selected {
			key := overviewKey(item, "")
			if seen[key.workloadIdentity] {
				continue
			}
			seen[key.workloadIdentity] = true
			if !yield(key) {
				return
			}
		}
	}
}

func selectedWorkloadCoverage(selected []workload.Workload, current map[workloadKey]*protoapi.Workload) (*workload.VulnerabilityCoverageCounts, error) {
	counts := &workload.VulnerabilityCoverageCounts{}
	for key := range uniqueSummaryWorkloads(selected) {
		row := current[key.workload]
		if key.image == "" || row.GetImageReference() != key.image {
			row = nil
		}
		scan, err := coverage(row)
		if err != nil {
			return nil, err
		}
		counts.TotalWorkloads++
		switch scan.Status {
		case VulnerabilityCoverageStatusScanned:
			counts.Scanned++
		case VulnerabilityCoverageStatusNoSbom:
			counts.NoSbom++
		case VulnerabilityCoverageStatusFailed:
			counts.Failed++
		case VulnerabilityCoverageStatusUnresolvedImage:
			counts.UnresolvedImage++
		case VulnerabilityCoverageStatusPending:
			counts.Pending++
		}
	}
	return counts, nil
}
