package serviceaccount

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/nais/api/internal/serviceaccount/serviceaccountsql"
)

type DeprecatedGraphQLFieldKind string

const (
	DeprecatedGraphQLFieldKindInput  DeprecatedGraphQLFieldKind = "INPUT"
	DeprecatedGraphQLFieldKindOutput DeprecatedGraphQLFieldKind = "OUTPUT"
)

type DeprecatedGraphQLField struct {
	FieldKind DeprecatedGraphQLFieldKind
	Reason    string
}

type DeprecatedGraphQLFieldUsage struct {
	DeprecatedGraphQLField
	Field    string
	LastSeen time.Time
}

type deprecatedGraphQLFieldsKey struct{}

// WithDeprecatedGraphQLFields supplies the active fields and their schema metadata.
// The map is owned by the GraphQL schema and must not be modified after startup.
func WithDeprecatedGraphQLFields(ctx context.Context, fields map[string]DeprecatedGraphQLField) context.Context {
	return context.WithValue(ctx, deprecatedGraphQLFieldsKey{}, fields)
}

func DeprecatedGraphQLUsage(ctx context.Context, accountID uuid.UUID) ([]*DeprecatedGraphQLFieldUsage, error) {
	return fromContext(ctx).deprecatedGraphQLUsageLoader.Load(ctx, accountID)
}

func deprecationCutoff() pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: time.Now().Add(-deprecatedGraphQLWindow), Valid: true}
}

func (l dataloader) deprecatedGraphQLUsage(ctx context.Context, ids []uuid.UUID) ([][]*DeprecatedGraphQLFieldUsage, []error) {
	fields, _ := ctx.Value(deprecatedGraphQLFieldsKey{}).(map[string]DeprecatedGraphQLField)
	rows, err := l.db.ListDeprecatedGraphQLUsage(ctx, serviceaccountsql.ListDeprecatedGraphQLUsageParams{
		AccountIds:   ids,
		Cutoff:       deprecationCutoff(),
		ActiveFields: slices.Collect(maps.Keys(fields)),
	})
	results := make([][]*DeprecatedGraphQLFieldUsage, len(ids))
	errs := make([]error, len(ids))
	if err != nil {
		for i := range errs {
			errs[i] = err
		}
		return results, errs
	}
	byAccount := groupDeprecatedGraphQLUsage(rows, fields)
	for i, id := range ids {
		results[i] = byAccount[id]
	}
	return results, errs
}

func groupDeprecatedGraphQLUsage(rows []*serviceaccountsql.DeprecatedGraphqlUsage, fields map[string]DeprecatedGraphQLField) map[uuid.UUID][]*DeprecatedGraphQLFieldUsage {
	byAccount := make(map[uuid.UUID][]*DeprecatedGraphQLFieldUsage)
	for _, row := range rows {
		byAccount[row.ServiceAccountID] = append(byAccount[row.ServiceAccountID], &DeprecatedGraphQLFieldUsage{
			DeprecatedGraphQLField: fields[row.Field], Field: row.Field, LastSeen: row.LastSeen.Time,
		})
	}
	return byAccount
}
