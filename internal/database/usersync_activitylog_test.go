//go:build integration_test

package database_test

import (
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestMoveUserSyncToActivityLog(t *testing.T) {
	ctx := t.Context()
	container, err := postgres.Run(ctx, "docker.io/postgres:16-alpine", postgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, container)
	if err != nil {
		t.Fatal(err)
	}
	dsn, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	provider, err := goose.NewProvider(goose.DialectPostgres, db, os.DirFS("migrations"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 89); err != nil {
		t.Fatal(err)
	}

	id, historicalRoleID, userID := uuid.New(), uuid.New(), uuid.New()
	createdAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO usersync_log_entries (id, created_at, action, user_id, user_name, user_email, role_name)
		VALUES ($1, $2, 'assign_role', $3, 'Some User', 'user@example.com', 'Admin'),
		       ($4, $2, 'assign_role', $3, 'Some User', 'user@example.com', 'Team creator')
	`, id, createdAt, userID, historicalRoleID); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	var legacySchemaExists bool
	if err := db.QueryRowContext(ctx, `
		SELECT to_regclass('usersync_log_entries') IS NOT NULL OR to_regtype('usersync_log_entry_action') IS NOT NULL
	`).Scan(&legacySchemaExists); err != nil {
		t.Fatal(err)
	}
	if legacySchemaExists {
		t.Error("legacy user sync log relation or action type still exists")
	}

	type entry struct {
		CreatedAt    time.Time
		Action       string
		ResourceName string
		UserID       uuid.UUID
		RoleName     string
		TeamSlug     *string
		Environment  *string
	}
	var got entry
	if err := db.QueryRowContext(ctx, `
		SELECT created_at, action, resource_name, (convert_from(data, 'UTF8')::jsonb ->> 'userID')::uuid,
		       convert_from(data, 'UTF8')::jsonb ->> 'roleName', team_slug, environment
		FROM activity_log_combined_view WHERE id = $1 AND resource_type = 'USER_SYNC'
	`, id).Scan(&got.CreatedAt, &got.Action, &got.ResourceName, &got.UserID, &got.RoleName, &got.TeamSlug, &got.Environment); err != nil {
		t.Fatal(err)
	}
	want := entry{CreatedAt: createdAt, Action: "GRANT_ADMIN", ResourceName: "user@example.com", UserID: userID, RoleName: "Admin"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("migrated event (-want +got):\n%s", diff)
	}
	var historicalAction, historicalRole string
	if err := db.QueryRowContext(ctx, `
		SELECT action, convert_from(data, 'UTF8')::jsonb ->> 'roleName'
		FROM activity_log_entries WHERE id = $1
	`, historicalRoleID).Scan(&historicalAction, &historicalRole); err != nil {
		t.Fatal(err)
	}
	if historicalAction != "ASSIGN_ROLE" || historicalRole != "Team creator" {
		t.Errorf("unexpected historical role event: action %q, role %q", historicalAction, historicalRole)
	}

	var queued bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM webhook_events WHERE activity_log_entries_id = $1)", id).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if queued {
		t.Error("historical user sync event was queued for webhook delivery")
	}
}
