//go:build integration_test

package issue

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/nais/api/internal/database"
	"github.com/nais/api/internal/issue/issuesql"
	"github.com/nais/api/internal/slug"
	"github.com/sirupsen/logrus"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestDeprecatedGraphQLIssueWindow(t *testing.T) {
	ctx := t.Context()
	container, err := postgres.Run(ctx, "docker.io/postgres:16-alpine",
		postgres.WithDatabase("deprecated_graphql_test"), postgres.WithUsername("test"), postgres.WithPassword("test"),
		postgres.BasicWaitStrategies(),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := container.Terminate(context.Background()); err != nil {
			t.Error(err)
		}
	})
	dsn, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	log := logrus.New()
	log.SetLevel(logrus.WarnLevel)
	pool, err := database.New(ctx, dsn, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `INSERT INTO teams (slug, purpose, slack_channel)
		VALUES ('team', 'Test', '#test'), ('other-team', 'Test', '#test')`); err != nil {
		t.Fatal(err)
	}
	account, other := uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO service_accounts (id, name, description, team_slug)
		VALUES ($1, 'client', 'Test', 'team'), ($2, 'client', 'Test', 'other-team')`, account, other); err != nil {
		t.Fatal(err)
	}
	q := issuesql.New(pool)
	now := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	timestamp := func(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
	if err := q.RecordDeprecatedGraphQLUsage(ctx, issuesql.RecordDeprecatedGraphQLUsageParams{
		AccountIds: []uuid.UUID{account, account, account, other},
		Fields:     []string{"Example/old", "Example/expired", "Example/removed", "Example/old"},
		SeenAt:     []pgtype.Timestamptz{timestamp(now), timestamp(now.Add(-48 * time.Hour)), timestamp(now), timestamp(now)},
	}); err != nil {
		t.Fatal(err)
	}
	if err := q.RecordDeprecatedGraphQLUsage(ctx, issuesql.RecordDeprecatedGraphQLUsageParams{
		AccountIds: []uuid.UUID{account}, Fields: []string{"Example/old"}, SeenAt: []pgtype.Timestamptz{timestamp(now.Add(-time.Hour))},
	}); err != nil {
		t.Fatal(err)
	}
	params := issuesql.ListDeprecatedGraphQLIssuesParams{
		TeamSlug: new(slug.Slug("team")), RowLimit: 10, Cutoff: timestamp(now.Add(-48 * time.Hour)),
		ActiveFields: []string{"Example/old", "Example/expired"},
	}
	rows, err := q.ListDeprecatedGraphQLIssues(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].AccountID != account {
		t.Fatalf("expected one warning for team account, got %v", rows)
	}
	issue := deprecatedGraphQLIssue(rows[0], map[string]string{"Example/old": "Use Example/current instead."})
	want := []*DeprecatedGraphQLFieldUsage{{Field: "Example/old", LastSeen: now, Reason: "Use Example/current instead."}}
	if diff := cmp.Diff(want, issue.Fields); diff != "" {
		t.Errorf("unexpected recent fields (-want +got):\n%s", diff)
	}
	params.Cutoff = timestamp(now)
	rows, err = q.ListDeprecatedGraphQLIssues(ctx, params)
	if err != nil || len(rows) != 0 {
		t.Fatalf("expected the last field to expire at 48 hours, got %v, %v", rows, err)
	}
}
