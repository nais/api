package user

import (
	"context"
	"maps"
	"slices"

	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/user/usersql"
)

func (c *UserConnection) Facets(ctx context.Context) (*UserFacets, error) {
	sources, isAdmin, query := c.filter.queryFilters()
	rows, err := db(ctx).FacetCounts(ctx, usersql.FacetCountsParams{
		Sources: sources,
		IsAdmin: isAdmin,
		Query:   query,
	})
	if err != nil {
		return nil, err
	}

	sourceCounts := make(map[UserSource]int)
	adminCounts := make(map[bool]int)
	for _, row := range rows {
		count := int(row.MatchingCount)
		if row.Source != nil {
			sourceCounts[UserSource(*row.Source)] += count
		}
		adminCounts[row.Admin] += count
	}

	facets := &UserFacets{
		Sources: make([]UserSourceFacetItem, 0, len(sourceCounts)),
		IsAdmin: make([]model.BooleanFacetItem, 0, len(adminCounts)),
	}
	for _, source := range slices.Sorted(maps.Keys(sourceCounts)) {
		facets.Sources = append(facets.Sources, UserSourceFacetItem{Source: source, Count: sourceCounts[source]})
	}
	for value, count := range adminCounts {
		facets.IsAdmin = append(facets.IsAdmin, model.BooleanFacetItem{Value: value, Count: count})
	}
	model.SortBooleanFacetItems(facets.IsAdmin)
	return facets, nil
}
