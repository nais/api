package graph

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"math/bits"
	"slices"
	"strconv"
	"strings"

	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/team"
	"github.com/nais/api/internal/v0s"
	"github.com/nais/api/internal/workload"
)

func orderedTeams(ctx context.Context, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor, order team.TeamOrder, filter *team.TeamFilter) (*team.TeamConnection, error) {
	afterOffset, afterBinding, err := decodeTeamOrderCursor(after)
	if err != nil {
		return nil, err
	}
	beforeOffset, beforeBinding, err := decodeTeamOrderCursor(before)
	if err != nil {
		return nil, err
	}
	page, err := pagination.ParsePage(first, afterOffset, last, beforeOffset)
	if err != nil {
		return nil, err
	}
	teams, err := team.ListFiltered(ctx, filter)
	if err != nil {
		return nil, err
	}
	var summaries map[slug.Slug]*v0s.VulnerabilitySelectionSummary
	if order.Field != team.TeamOrderFieldName {
		selections := make(map[slug.Slug][]workload.Workload, len(teams))
		for _, t := range teams {
			selections[t.Slug] = selectTeamWorkloads(ctx, t.Slug, nil)
		}
		summaries, err = v0s.BatchTeamSummaries(ctx, selections)
		if err != nil {
			return nil, err
		}
	}
	sortTeamSecurity(teams, order, summaries)
	key := struct {
		Order  team.TeamOrder
		Filter *team.TeamFilter
		Teams  []slug.Slug
	}{Order: order, Filter: filter, Teams: make([]slug.Slug, 0, len(teams))}
	for _, t := range teams {
		key.Teams = append(key.Teams, t.Slug)
	}
	data, err := json.Marshal(key)
	if err != nil {
		return nil, fmt.Errorf("encode team ordering selection: %w", err)
	}
	binding := fmt.Sprintf("teams:%x", sha256.Sum256(data))
	if (afterBinding != "" && afterBinding != binding) || (beforeBinding != "" && beforeBinding != binding) {
		return nil, apierror.Errorf("Cursor does not belong to this team ordering or selection; restart without a cursor")
	}
	conn := pagination.NewConnection(pagination.Slice(teams, page), page, len(teams))
	for i := range conn.Edges {
		cursor := &conn.Edges[i].Cursor
		cursor.Keyset = binding + ":" + strconv.Itoa(cursor.Offset)
	}
	return conn, nil
}

func decodeTeamOrderCursor(c *pagination.Cursor) (*pagination.Cursor, string, error) {
	if c == nil {
		return nil, "", nil
	}
	binding, value, ok := strings.Cut(strings.TrimPrefix(c.Keyset, "teams:"), ":")
	offset, err := strconv.Atoi(value)
	if !strings.HasPrefix(c.Keyset, "teams:") || !ok || err != nil || offset < 0 || offset >= math.MaxInt32 {
		return nil, "", apierror.Errorf("Invalid cursor for this team ordering; restart without a cursor")
	}
	return &pagination.Cursor{Offset: offset}, "teams:" + binding, nil
}

func sortTeamSecurity(teams []*team.Team, order team.TeamOrder, summaries map[slug.Slug]*v0s.VulnerabilitySelectionSummary) {
	slices.SortFunc(teams, func(a, b *team.Team) int {
		tie := cmp.Compare(a.Slug, b.Slug)
		result := tie
		if order.Field != team.TeamOrderFieldName {
			x, y := summaries[a.Slug], summaries[b.Slug]
			xm, ym := measurableTeamOrder(order.Field, x), measurableTeamOrder(order.Field, y)
			if xm != ym {
				if xm {
					return -1
				}
				return 1
			}
			if !xm {
				return tie
			}
			if order.Field == team.TeamOrderFieldScanCoverage {
				xh, xl := bits.Mul64(uint64(x.Coverage.Scanned), uint64(y.Coverage.TotalWorkloads))
				yh, yl := bits.Mul64(uint64(y.Coverage.Scanned), uint64(x.Coverage.TotalWorkloads))
				result = cmp.Or(cmp.Compare(xh, yh), cmp.Compare(xl, yl))
			} else {
				result = cmp.Compare(teamSecurityCount(order.Field, x), teamSecurityCount(order.Field, y))
			}
		}
		if order.Direction == model.OrderDirectionDesc {
			result = -result
		}
		return cmp.Or(result, tie)
	})
}

func measurableTeamOrder(field team.TeamOrderField, s *v0s.VulnerabilitySelectionSummary) bool {
	switch field {
	case team.TeamOrderFieldTotalWorkloads:
		return true
	case team.TeamOrderFieldScanCoverage:
		return s.Coverage.TotalWorkloads > 0
	default:
		return s.Coverage.Scanned > 0
	}
}

func teamSecurityCount(field team.TeamOrderField, s *v0s.VulnerabilitySelectionSummary) int64 {
	switch field {
	case team.TeamOrderFieldTotalWorkloads:
		return int64(s.Coverage.TotalWorkloads)
	case team.TeamOrderFieldUniqueKev:
		return s.KnownExploitedVulnerabilityCount
	case team.TeamOrderFieldCritical:
		return s.CountsBySeverity.Critical
	case team.TeamOrderFieldHigh:
		return s.CountsBySeverity.High
	case team.TeamOrderFieldMedium:
		return s.CountsBySeverity.Medium
	case team.TeamOrderFieldLow:
		return s.CountsBySeverity.Low
	default:
		return s.CountsBySeverity.Unknown
	}
}
