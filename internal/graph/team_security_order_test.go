package graph

import (
	"slices"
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
	summary := func(total, scanned int, count int64) *v0s.VulnerabilitySelectionSummary {
		return &v0s.VulnerabilitySelectionSummary{
			Coverage:                         &workload.VulnerabilityCoverageCounts{TotalWorkloads: total, Scanned: scanned},
			KnownExploitedVulnerabilityCount: count,
			CountsBySeverity: &v0s.VulnerabilitySeverityCounts{
				Critical: count, High: count, Medium: count, Low: count, Unknown: count,
			},
		}
	}
	summaries := map[slug.Slug]*v0s.VulnerabilitySelectionSummary{
		"a-empty": summary(0, 0, 0), "b-pending": summary(3, 0, 0),
		"c-clean": summary(3, 1, 0), "d-findings": summary(6, 2, 1), "e-findings": summary(3, 2, 1),
	}
	for _, field := range team.AllTeamOrderFields {
		if field == team.TeamOrderFieldSlug {
			continue
		}
		t.Run(string(field), func(t *testing.T) {
			var asc, desc []slug.Slug
			switch field {
			case team.TeamOrderFieldName:
				asc = []slug.Slug{"a-empty", "b-pending", "c-clean", "d-findings", "e-findings"}
				desc = slices.Clone(asc)
				slices.Reverse(desc)
			case team.TeamOrderFieldTotalWorkloads:
				asc = []slug.Slug{"a-empty", "b-pending", "c-clean", "e-findings", "d-findings"}
				desc = []slug.Slug{"d-findings", "b-pending", "c-clean", "e-findings", "a-empty"}
			case team.TeamOrderFieldScanCoverage:
				asc = []slug.Slug{"b-pending", "c-clean", "d-findings", "e-findings", "a-empty"}
				desc = []slug.Slug{"e-findings", "c-clean", "d-findings", "b-pending", "a-empty"}
			default:
				asc = []slug.Slug{"c-clean", "d-findings", "e-findings", "a-empty", "b-pending"}
				desc = []slug.Slug{"d-findings", "e-findings", "c-clean", "a-empty", "b-pending"}
			}
			teams := []*team.Team{{Slug: "e-findings"}, {Slug: "b-pending"}, {Slug: "d-findings"}, {Slug: "a-empty"}, {Slug: "c-clean"}}
			for _, tt := range []struct {
				direction model.OrderDirection
				want      []slug.Slug
			}{{model.OrderDirectionAsc, asc}, {model.OrderDirectionDesc, desc}} {
				sortTeamSecurity(teams, team.TeamOrder{Field: field, Direction: tt.direction}, summaries)
				got := make([]slug.Slug, len(teams))
				for i, team := range teams {
					got[i] = team.Slug
				}
				if diff := cmp.Diff(tt.want, got); diff != "" {
					t.Errorf("%s (-want +got):\n%s", tt.direction, diff)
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
