package issue

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/issue/issuesql"
	"github.com/nais/api/internal/serviceaccount"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/team"
)

type (
	DeprecatedGraphQLIssueConnection = pagination.Connection[*DeprecatedGraphQLIssue]
	DeprecatedGraphQLIssueEdge       = pagination.Edge[*DeprecatedGraphQLIssue]
)

type DeprecatedGraphQLIssue struct {
	accountID          uuid.UUID
	ServiceAccountName string
	Fields             []*DeprecatedGraphQLFieldUsage
}

type DeprecatedGraphQLFieldUsage struct {
	Field    string
	LastSeen time.Time
	Reason   string
}

func (*DeprecatedGraphQLIssue) IsNode()            {}
func (*DeprecatedGraphQLIssue) Severity() Severity { return SeverityWarning }
func (*DeprecatedGraphQLIssue) Message() string {
	return "This service account used deprecated GraphQL fields in the last 48 hours."
}

func (i *DeprecatedGraphQLIssue) ID() ident.Ident {
	return ident.NewIdent(deprecatedGraphQLIdentKey, i.accountID.String())
}

type deprecatedFieldReasonsKey struct{}

// WithDeprecatedFieldReasons supplies the active field coordinates and their migration guidance.
// The map is owned by the GraphQL schema and must not be modified after startup.
func WithDeprecatedFieldReasons(ctx context.Context, reasons map[string]string) context.Context {
	return context.WithValue(ctx, deprecatedFieldReasonsKey{}, reasons)
}

func deprecatedFieldReasons(ctx context.Context) map[string]string {
	reasons, _ := ctx.Value(deprecatedFieldReasonsKey{}).(map[string]string)
	return reasons
}

func canViewDeprecatedGraphQLIssues(ctx context.Context, teamSlug slug.Slug) (bool, error) {
	actor := authz.ActorFromContext(ctx)
	if actor == nil {
		return false, nil
	}
	if actor.User.IsAdmin() {
		return true, nil
	}
	if actor.User.IsServiceAccount() {
		account, ok := actor.User.(*serviceaccount.ServiceAccount)
		return ok && account.TeamSlug != nil && *account.TeamSlug == teamSlug, nil
	}
	return team.UserIsMember(ctx, teamSlug, actor.User.GetID())
}

func ListDeprecatedGraphQLIssues(ctx context.Context, teamSlug slug.Slug, page *pagination.Pagination) (*DeprecatedGraphQLIssueConnection, error) {
	allowed, err := canViewDeprecatedGraphQLIssues(ctx, teamSlug)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, apierror.ErrForbidden
	}
	reasons := deprecatedFieldReasons(ctx)
	rows, err := db(ctx).ListDeprecatedGraphQLIssues(ctx, issuesql.ListDeprecatedGraphQLIssuesParams{
		TeamSlug:     &teamSlug,
		Cutoff:       deprecationCutoff(),
		ActiveFields: slices.Collect(maps.Keys(reasons)),
		RowOffset:    page.Offset(),
		RowLimit:     page.Limit(),
	})
	if err != nil {
		return nil, err
	}
	var total int64
	if len(rows) > 0 {
		total = rows[0].TotalCount
	}
	return pagination.NewConvertConnection(rows, page, total, func(row *issuesql.ListDeprecatedGraphQLIssuesRow) *DeprecatedGraphQLIssue {
		return deprecatedGraphQLIssue(row, reasons)
	}), nil
}

func getDeprecatedGraphQLIssue(ctx context.Context, id ident.Ident) (*DeprecatedGraphQLIssue, error) {
	accountID, err := uuid.Parse(id.ID)
	if err != nil {
		return nil, err
	}
	reasons := deprecatedFieldReasons(ctx)
	rows, err := db(ctx).ListDeprecatedGraphQLIssues(ctx, issuesql.ListDeprecatedGraphQLIssuesParams{
		AccountID:    &accountID,
		Cutoff:       deprecationCutoff(),
		ActiveFields: slices.Collect(maps.Keys(reasons)),
		RowLimit:     1,
	})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 || rows[0].TeamSlug == nil {
		return nil, pgx.ErrNoRows
	}
	allowed, err := canViewDeprecatedGraphQLIssues(ctx, *rows[0].TeamSlug)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, pgx.ErrNoRows
	}
	return deprecatedGraphQLIssue(rows[0], reasons), nil
}

func deprecationCutoff() pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: time.Now().Add(-deprecatedGraphQLWindow), Valid: true}
}

func deprecatedGraphQLIssue(row *issuesql.ListDeprecatedGraphQLIssuesRow, reasons map[string]string) *DeprecatedGraphQLIssue {
	issue := &DeprecatedGraphQLIssue{accountID: row.AccountID, ServiceAccountName: row.AccountName}
	for i, field := range row.Fields {
		issue.Fields = append(issue.Fields, &DeprecatedGraphQLFieldUsage{Field: field, LastSeen: row.SeenAt[i].Time, Reason: reasons[field]})
	}
	return issue
}
