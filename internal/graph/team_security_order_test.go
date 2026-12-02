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
	summary := func(total, scanned int, kev int64) *v0s.VulnerabilitySelectionSummary {
		return &v0s.VulnerabilitySelectionSummary{
			Coverage:                         &workload.VulnerabilityCoverageCounts{TotalWorkloads: total, Scanned: scanned},
			KnownExploitedVulnerabilityCount: kev,
		}
	}
	summaries := map[slug.Slug]*v0s.VulnerabilitySelectionSummary{
		"a-empty":    summary(0, 0, 0),
		"b-pending":  summary(3, 0, 0),
		"c-clean":    summary(3, 1, 0),
		"d-findings": summary(6, 2, 1),
		"e-findings": summary(3, 2, 1),
	}
	const c, d, e = "c-clean", "d-findings", "e-findings"
	for _, tt := range []struct {
		field     team.TeamOrderField
		asc, desc []slug.Slug
	}{
		{team.TeamOrderFieldScanCoverage, []slug.Slug{"b-pending", c, d, e, "a-empty"}, []slug.Slug{e, c, d, "b-pending", "a-empty"}},
		{team.TeamOrderFieldUniqueKnownExploitedVulnerabilities, []slug.Slug{c, d, e, "a-empty", "b-pending"}, []slug.Slug{d, e, c, "a-empty", "b-pending"}},
	} {
		t.Run(string(tt.field), func(t *testing.T) {
			teams := []*team.Team{{Slug: "e-findings"}, {Slug: "b-pending"}, {Slug: "d-findings"}, {Slug: "a-empty"}, {Slug: "c-clean"}}
			for _, order := range []struct {
				direction model.OrderDirection
				want      []slug.Slug
			}{{model.OrderDirectionAsc, tt.asc}, {model.OrderDirectionDesc, tt.desc}} {
				sortTeamSecurity(teams, team.TeamOrder{Field: tt.field, Direction: order.direction}, summaries)
				got := make([]slug.Slug, len(teams))
				for i, team := range teams {
					got[i] = team.Slug
				}
				if diff := cmp.Diff(order.want, got); diff != "" {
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
