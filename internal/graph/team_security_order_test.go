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
	for _, tt := range []struct {
		direction model.OrderDirection
		want      []slug.Slug
	}{
		{model.OrderDirectionAsc, []slug.Slug{"c-clean", "d-findings", "e-findings", "a-empty", "b-pending"}},
		{model.OrderDirectionDesc, []slug.Slug{"d-findings", "e-findings", "c-clean", "a-empty", "b-pending"}},
	} {
		t.Run(string(tt.direction), func(t *testing.T) {
			teams := []*team.Team{{Slug: "e-findings"}, {Slug: "b-pending"}, {Slug: "d-findings"}, {Slug: "a-empty"}, {Slug: "c-clean"}}
			sortTeamSecurity(teams, tt.direction, summaries)
			got := make([]slug.Slug, len(teams))
			for i, team := range teams {
				got[i] = team.Slug
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("team order (-want +got):\n%s", diff)
			}
		})
	}
}

func TestTeamOrderRejectsLegacyCursor(t *testing.T) {
	if _, _, err := decodeTeamOrderCursor(&pagination.Cursor{Offset: 3}); err == nil {
		t.Fatal("accepted a cursor from the legacy slug ordering")
	}
}
