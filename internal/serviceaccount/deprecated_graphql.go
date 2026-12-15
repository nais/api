package serviceaccount

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/serviceaccount/serviceaccountsql"
)

type DeprecatedGraphQLFieldUsage struct {
	Field    string
	LastSeen time.Time
	Reason   string
}

type deprecatedFieldReasonsKey struct{}

// WithDeprecatedFieldReasons supplies the active field coordinates and their migration guidance.
// The map is owned by the GraphQL schema and must not be modified after startup.
func WithDeprecatedFieldReasons(ctx context.Context, reasons map[string]string) context.Context {
	return context.WithValue(ctx, deprecatedFieldReasonsKey{}, reasons)
}

func DeprecatedGraphQLUsage(ctx context.Context, account *ServiceAccount) ([]*DeprecatedGraphQLFieldUsage, error) {
	if !canViewDeprecatedGraphQLUsage(authz.ActorFromContext(ctx), account) {
		return []*DeprecatedGraphQLFieldUsage{}, nil
	}
	return fromContext(ctx).deprecatedGraphQLUsageLoader.Load(ctx, account.UUID)
}

func canViewDeprecatedGraphQLUsage(actor *authz.Actor, account *ServiceAccount) bool {
	if actor == nil || account.TeamSlug == nil {
		return false
	}
	if actor.User.IsAdmin() {
		return true
	}
	if actor.User.IsServiceAccount() {
		viewer, ok := actor.User.(*ServiceAccount)
		return ok && viewer.TeamSlug != nil && *viewer.TeamSlug == *account.TeamSlug
	}
	for _, role := range actor.Roles {
		if role.TargetTeamSlug != nil && *role.TargetTeamSlug == *account.TeamSlug && (role.Name == "Team member" || role.Name == "Team owner") {
			return true
		}
	}
	return false
}

func deprecationCutoff() pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: time.Now().Add(-deprecatedGraphQLWindow), Valid: true}
}

func (l dataloader) deprecatedGraphQLUsage(ctx context.Context, ids []uuid.UUID) ([][]*DeprecatedGraphQLFieldUsage, []error) {
	reasons, _ := ctx.Value(deprecatedFieldReasonsKey{}).(map[string]string)
	rows, err := l.db.ListDeprecatedGraphQLUsage(ctx, serviceaccountsql.ListDeprecatedGraphQLUsageParams{
		AccountIds:   ids,
		Cutoff:       deprecationCutoff(),
		ActiveFields: slices.Collect(maps.Keys(reasons)),
	})
	results := make([][]*DeprecatedGraphQLFieldUsage, len(ids))
	errs := make([]error, len(ids))
	if err != nil {
		for i := range errs {
			errs[i] = err
		}
		return results, errs
	}
	byAccount := groupDeprecatedGraphQLUsage(rows, reasons)
	for i, id := range ids {
		results[i] = byAccount[id]
	}
	return results, errs
}

func groupDeprecatedGraphQLUsage(rows []*serviceaccountsql.DeprecatedGraphqlUsage, reasons map[string]string) map[uuid.UUID][]*DeprecatedGraphQLFieldUsage {
	byAccount := make(map[uuid.UUID][]*DeprecatedGraphQLFieldUsage)
	for _, row := range rows {
		byAccount[row.ServiceAccountID] = append(byAccount[row.ServiceAccountID], &DeprecatedGraphQLFieldUsage{
			Field: row.Field, LastSeen: row.LastSeen.Time, Reason: reasons[row.Field],
		})
	}
	return byAccount
}
