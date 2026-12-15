//go:build integration_test

package serviceaccount

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/nais/api/internal/database"
	"github.com/nais/api/internal/serviceaccount/serviceaccountsql"
	"github.com/sirupsen/logrus"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestDeprecatedGraphQLUsageWindow(t *testing.T) {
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
	q := serviceaccountsql.New(pool)
	now := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	timestamp := func(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
	if err := q.RecordDeprecatedGraphQLUsage(ctx, serviceaccountsql.RecordDeprecatedGraphQLUsageParams{
		AccountIds: []uuid.UUID{account, account, account, other},
		Fields:     []string{"Example/old", "Example/expired", "Example/removed", "Example/old"},
		SeenAt:     []pgtype.Timestamptz{timestamp(now), timestamp(now.Add(-48 * time.Hour)), timestamp(now), timestamp(now)},
	}); err != nil {
		t.Fatal(err)
	}
	if err := q.RecordDeprecatedGraphQLUsage(ctx, serviceaccountsql.RecordDeprecatedGraphQLUsageParams{
		AccountIds: []uuid.UUID{account}, Fields: []string{"Example/old"}, SeenAt: []pgtype.Timestamptz{timestamp(now.Add(-time.Hour))},
	}); err != nil {
		t.Fatal(err)
	}
	params := serviceaccountsql.ListDeprecatedGraphQLUsageParams{
		AccountIds: []uuid.UUID{account, other}, Cutoff: timestamp(now.Add(-48 * time.Hour)),
		ActiveFields: []string{"Example/old", "Example/expired"},
	}
	rows, err := q.ListDeprecatedGraphQLUsage(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	metadata := DeprecatedGraphQLField{FieldKind: DeprecatedGraphQLFieldKindInput, Reason: "Use Example/current instead."}
	byAccount := groupDeprecatedGraphQLUsage(rows, map[string]DeprecatedGraphQLField{"Example/old": metadata})
	fields := []*DeprecatedGraphQLFieldUsage{{Field: "Example/old", LastSeen: now, DeprecatedGraphQLField: metadata}}
	if diff := cmp.Diff(map[uuid.UUID][]*DeprecatedGraphQLFieldUsage{account: fields, other: fields}, byAccount); diff != "" {
		t.Errorf("unexpected recent fields by account (-want +got):\n%s", diff)
	}
	params.Cutoff = timestamp(now)
	rows, err = q.ListDeprecatedGraphQLUsage(ctx, params)
	if err != nil || len(rows) != 0 {
		t.Fatalf("expected the last field to expire at 48 hours, got %v, %v", rows, err)
	}
}
