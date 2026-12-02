package graph

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/team"
	"github.com/nais/api/internal/v0s"
	"github.com/nais/api/internal/workload"
)

func TestSortTeamSecurity(t *testing.T) {
	summary := func(total, scanned int, kev, critical, high, medium, low, unknown int64) *v0s.VulnerabilitySelectionSummary {
		return &v0s.VulnerabilitySelectionSummary{
			Coverage:                         &workload.VulnerabilityCoverageCounts{TotalWorkloads: total, Scanned: scanned},
			KnownExploitedVulnerabilityCount: kev,
			CountsBySeverity: &v0s.VulnerabilitySeverityCounts{
				Critical: critical, High: high, Medium: medium, Low: low, Unknown: unknown,
			},
		}
	}
	summaries := map[slug.Slug]*v0s.VulnerabilitySelectionSummary{
		"a-empty":    summary(0, 0, 0, 0, 0, 0, 0, 0),
		"b-pending":  summary(3, 0, 0, 0, 0, 0, 0, 0),
		"c-clean":    summary(3, 1, 0, 0, 0, 0, 0, 1),
		"d-findings": summary(6, 2, 1, 1, 2, 0, 1, 2),
		"e-findings": summary(3, 2, 1, 2, 1, 1, 0, 0),
	}
	const c, d, e = "c-clean", "d-findings", "e-findings"
	for _, tt := range []struct {
		field     team.TeamOrderField
		asc, desc []slug.Slug
	}{
		{team.TeamOrderFieldScanCoverage, []slug.Slug{"b-pending", c, d, e, "a-empty"}, []slug.Slug{e, c, d, "b-pending", "a-empty"}},
		{team.TeamOrderFieldUniqueKev, []slug.Slug{c, d, e}, []slug.Slug{d, e, c}},
		{team.TeamOrderFieldCritical, []slug.Slug{c, d, e}, []slug.Slug{e, d, c}},
		{team.TeamOrderFieldHigh, []slug.Slug{c, e, d}, []slug.Slug{d, e, c}},
		{team.TeamOrderFieldMedium, []slug.Slug{c, d, e}, []slug.Slug{e, c, d}},
		{team.TeamOrderFieldLow, []slug.Slug{c, e, d}, []slug.Slug{d, c, e}},
		{team.TeamOrderFieldUnknown, []slug.Slug{e, c, d}, []slug.Slug{d, c, e}},
	} {
		t.Run(string(tt.field), func(t *testing.T) {
			teams := []*team.Team{{Slug: "e-findings"}, {Slug: "b-pending"}, {Slug: "d-findings"}, {Slug: "a-empty"}, {Slug: "c-clean"}}
			for _, order := range []struct {
				direction model.OrderDirection
				want      []slug.Slug
			}{{model.OrderDirectionAsc, tt.asc}, {model.OrderDirectionDesc, tt.desc}} {
				want := order.want
				if tt.field != team.TeamOrderFieldScanCoverage {
					want = append(want, "a-empty", "b-pending")
				}
				sortTeamSecurity(teams, team.TeamOrder{Field: tt.field, Direction: order.direction}, summaries)
				got := make([]slug.Slug, len(teams))
				for i, team := range teams {
					got[i] = team.Slug
				}
				if diff := cmp.Diff(want, got); diff != "" {
					t.Errorf("%s (-want +got):\n%s", order.direction, diff)
				}
			}
		})
	}
}

func TestTeamOrderRejectsLegacyCursor(t *testing.T) {
	if _, _, err := decodeTeamOrderCursor(&pagination.Cursor{Offset: 3}); err == nil {
		t.Fatal("accepted a cursor from the legacy slug ordering")
	}
}
