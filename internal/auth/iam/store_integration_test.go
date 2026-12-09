//go:build integration_test

package iam_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/auth/iam/iamsql"
	_ "github.com/nais/api/internal/auth/iamcatalog"
	"github.com/nais/api/internal/database"
	"github.com/nais/api/internal/github/repository"
	"github.com/nais/api/internal/slug"
	"github.com/pressly/goose/v3"
	"github.com/sirupsen/logrus"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func databaseTimestamp(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

func startIAMTestDatabase(t *testing.T) (context.Context, *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()

	dsn := os.Getenv("IAM_TEST_DATABASE_DSN")
	if dsn == "" {
		container, err := postgres.Run(ctx, "docker.io/postgres:16-alpine",
			postgres.WithDatabase("iam_test"),
			postgres.WithUsername("test"),
			postgres.WithPassword("test"),
			postgres.BasicWaitStrategies(),
		)
		if err != nil {
			t.Fatalf("start postgres container: %v", err)
		}
		t.Cleanup(func() {
			_ = container.Terminate(context.Background())
		})

		dsn, err = container.ConnectionString(ctx, "sslmode=disable")
		if err != nil {
			t.Fatalf("connection string: %v", err)
		}
	} else {
		sqlClean, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("sql.Open clean: %v", err)
		}
		_, _ = sqlClean.ExecContext(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`)
		_ = sqlClean.Close()
	}

	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	log := logrus.New()
	log.SetOutput(io.Discard)
	goose.SetLogger(log)
	goose.SetBaseFS(os.DirFS(filepath.Join("..", "..", "database")))
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatalf("set goose dialect: %v", err)
	}
	if err := goose.UpContext(ctx, sqlDB, "migrations"); err != nil {
		t.Fatalf("goose up: %v", err)
	}
	// Verify the IAM schema and roster grants can be rolled back and reapplied.
	if err := goose.DownToContext(ctx, sqlDB, "migrations", 88); err != nil {
		t.Fatalf("goose down to before IAM: %v", err)
	}
	if err := goose.UpContext(ctx, sqlDB, "migrations"); err != nil {
		t.Fatalf("goose reapply IAM migrations: %v", err)
	}

	pool, err := database.NewPool(ctx, dsn, log, false)
	if err != nil {
		t.Fatalf("database.NewPool: %v", err)
	}
	t.Cleanup(pool.Close)

	ctx = database.NewLoaderContext(ctx, pool)
	ctx = repository.NewLoaderContext(ctx, pool)
	ctx = iam.NewContext(ctx, pool)
	return ctx, pool
}

func seedTeamAndUser(t *testing.T, ctx context.Context, pool *pgxpool.Pool, teamSlug slug.Slug, email string) uuid.UUID {
	t.Helper()
	if teamSlug != "" {
		_, err := pool.Exec(ctx, `
			INSERT INTO teams (slug, purpose, slack_channel)
			SELECT $1::slug, 'test team', '#test'
			WHERE NOT EXISTS (SELECT 1 FROM teams WHERE slug = $1::slug)
		`, teamSlug)
		if err != nil {
			t.Fatalf("insert team %s: %v", teamSlug, err)
		}
	}

	var uid uuid.UUID
	err := pool.QueryRow(ctx, `
		INSERT INTO users (name, email, external_id)
		VALUES ($1, $2, $3)
		RETURNING id
	`, email, email, "ext-"+email).Scan(&uid)
	if err != nil {
		t.Fatalf("insert user %s: %v", email, err)
	}
	return uid
}

func TestStorageRoleVisibilityAndBindingIntegrity(t *testing.T) {
	ctx, pool := startIAMTestDatabase(t)
	q := iamsql.New(pool)

	teamA := slug.Slug("payments")
	teamB := slug.Slug("billing")
	aliceID := seedTeamAndUser(t, ctx, pool, teamA, "alice@example.com")
	_ = seedTeamAndUser(t, ctx, pool, teamB, "bob@example.com")

	// Same-named custom roles in different teams must both succeed and remain isolated.
	roleA, err := q.CreateCustomRole(ctx, iamsql.CreateCustomRoleParams{
		OwnerScope:    string(iam.RoleOwnerTeam),
		OwnerTeamSlug: &teamA,
		Name:          "Deployer",
		Description:   "Payments deployer",
	})
	if err != nil {
		t.Fatalf("create role in team A: %v", err)
	}
	if err := q.AddCustomRolePermission(ctx, iamsql.AddCustomRolePermissionParams{
		RoleID:     roleA.ID,
		Permission: "applications.update",
	}); err != nil {
		t.Fatalf("add permission to role A: %v", err)
	}

	roleB, err := q.CreateCustomRole(ctx, iamsql.CreateCustomRoleParams{
		OwnerScope:    string(iam.RoleOwnerTeam),
		OwnerTeamSlug: &teamB,
		Name:          "Deployer",
		Description:   "Billing deployer",
	})
	if err != nil {
		t.Fatalf("create same-named role in team B: %v", err)
	}

	visibleA, err := iam.ListVisibleRoles(ctx, &teamA)
	if err != nil {
		t.Fatalf("ListVisibleRoles(teamA): %v", err)
	}
	hasRoleA, hasRoleB := false, false
	for _, r := range visibleA {
		if r.ID == roleA.ID {
			hasRoleA = true
		}
		if r.ID == roleB.ID {
			hasRoleB = true
		}
	}
	if !hasRoleA || hasRoleB {
		t.Errorf("visibility mismatch for team A: hasRoleA=%v, hasRoleB=%v", hasRoleA, hasRoleB)
	}

	// Binding team A's role inside team A succeeds.
	bindingA, err := q.CreateBinding(ctx, iamsql.CreateBindingParams{
		PrincipalKind:      string(iam.PrincipalUser),
		UserID:             &aliceID,
		RoleID:             roleA.ID,
		ScopeType:          string(iam.ScopeTeam),
		ScopeTeamSlug:      &teamA,
		GrantedPermissions: []string{"applications.update"},
		Source:             string(iam.BindingSourceManual),
		IssuedByKind:       string(iam.PrincipalSystem),
		IssuedByIdentity:   "test",
	})
	if err != nil {
		t.Fatalf("bind roleA in teamA: %v", err)
	}

	// Deleting a custom role while active bindings exist must be rejected.
	if _, err := q.DeleteCustomRole(ctx, roleA.ID); err == nil {
		t.Error("expected deleting custom role with active binding to fail")
	}

	// Binding team A's role in team B must fail at database level.
	if _, err := q.CreateBinding(ctx, iamsql.CreateBindingParams{
		PrincipalKind:      string(iam.PrincipalUser),
		UserID:             &aliceID,
		RoleID:             roleA.ID,
		ScopeType:          string(iam.ScopeTeam),
		ScopeTeamSlug:      &teamB,
		GrantedPermissions: []string{"applications.update"},
		Source:             string(iam.BindingSourceManual),
		IssuedByKind:       string(iam.PrincipalSystem),
		IssuedByIdentity:   "test",
	}); err == nil {
		t.Error("expected binding teamA custom role in teamB to fail")
	}

	// Binding team A's role at TENANT scope must fail at database level.
	if _, err := q.CreateBinding(ctx, iamsql.CreateBindingParams{
		PrincipalKind:      string(iam.PrincipalUser),
		UserID:             &aliceID,
		RoleID:             roleA.ID,
		ScopeType:          string(iam.ScopeTenant),
		GrantedPermissions: []string{"applications.update"},
		Source:             string(iam.BindingSourceManual),
		IssuedByKind:       string(iam.PrincipalSystem),
		IssuedByIdentity:   "test",
	}); err == nil {
		t.Error("expected binding teamA custom role at TENANT scope to fail")
	}

	// Team-owned service account cannot be bound in another team or at tenant scope.
	var saID uuid.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO service_accounts (name, description, team_slug)
		VALUES ('payments-sa', 'Payments SA', $1)
		RETURNING id
	`, teamA).Scan(&saID); err != nil {
		t.Fatalf("insert service account: %v", err)
	}
	if _, err := q.CreateBinding(ctx, iamsql.CreateBindingParams{
		PrincipalKind:      string(iam.PrincipalServiceAccount),
		ServiceAccountID:   &saID,
		RoleID:             iam.RoleIDApplicationWriter,
		ScopeType:          string(iam.ScopeTeam),
		ScopeTeamSlug:      &teamB,
		GrantedPermissions: []string{},
		Source:             string(iam.BindingSourceManual),
		IssuedByKind:       string(iam.PrincipalSystem),
		IssuedByIdentity:   "test",
	}); err == nil {
		t.Error("expected binding teamA service account in teamB to fail")
	}

	_ = bindingA
}

func TestDeleteCustomRole(t *testing.T) {
	ctx, pool := startIAMTestDatabase(t)
	q := iamsql.New(pool)
	adminID := seedTeamAndUser(t, ctx, pool, "", "admin@example.com")
	recipientID := seedTeamAndUser(t, ctx, pool, "", "recipient@example.com")
	admin := iam.UserPrincipal(adminID, "admin@example.com")
	recipient := iam.UserPrincipal(recipientID, "recipient@example.com")
	if _, err := iam.BootstrapTenantAdmin(ctx, adminID, "test setup"); err != nil {
		t.Fatal(err)
	}
	createRole := func(t *testing.T, name string) uuid.UUID {
		t.Helper()
		role, err := iam.CreateRole(ctx, admin, iam.CreateRoleInput{
			OwnerScope: iam.RoleOwnerTenant, Name: name, Permissions: []iam.Permission{"jobs.update"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return role.ID
	}
	grant := func(ctx context.Context, roleID uuid.UUID) (*iam.Binding, error) {
		return iam.GrantBinding(ctx, admin, iam.GrantBindingInput{
			Principal: recipient, RoleID: roleID, ScopeType: iam.ScopeTenant,
		})
	}

	t.Run("preserves expired and revoked grants", func(t *testing.T) {
		roleID := createRole(t, "Historical role")
		issuerID := seedTeamAndUser(t, ctx, pool, "", "issuer@example.com")
		var past time.Time
		if err := pool.QueryRow(ctx, `SELECT clock_timestamp() - interval '1 minute'`).Scan(&past); err != nil {
			t.Fatal(err)
		}
		expiredParams := iamsql.CreateBindingParams{
			PrincipalKind: string(iam.PrincipalUser), UserID: &recipientID,
			RoleID: roleID, GrantedPermissions: []string{"jobs.update"},
			ScopeType: string(iam.ScopeTenant), ExpiresAt: databaseTimestamp(past),
			Source: string(iam.BindingSourceManual), IssuedByKind: string(iam.PrincipalUser),
			IssuedByIdentity: "issuer@example.com", IssuedByUserID: &issuerID,
		}
		expired, err := q.CreateBinding(ctx, expiredParams)
		if err != nil {
			t.Fatal(err)
		}
		active, err := grant(ctx, roleID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := iam.RevokeBinding(ctx, admin, iam.RevokeBindingInput{BindingID: active.ID, Reason: "test revocation"}); err != nil {
			t.Fatal(err)
		}
		revoked, err := q.GetBindingByID(ctx, active.ID)
		if err != nil {
			t.Fatal(err)
		}

		if err := iam.DeleteRole(ctx, admin, roleID); err != nil {
			t.Fatal(err)
		}
		if _, err := iam.GetRole(ctx, roleID); !errors.Is(err, iam.ErrRoleNotFound) {
			t.Errorf("expected deleted role to be absent, got %v", err)
		}
		for _, want := range []*iamsql.IamBinding{expired, revoked} {
			got, err := q.GetBindingByID(ctx, want.ID)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("historical grant changed (-want +got):\n%s", diff)
			}
		}

		if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, issuerID); err != nil {
			t.Fatalf("delete historical grant issuer: %v", err)
		}
		if got, err := q.GetBindingByID(ctx, expired.ID); err != nil || got.IssuedByUserID != nil {
			t.Fatalf("historical grant issuer reference was not cleared: %+v, %v", got, err)
		}
		if _, err := q.CreateBinding(ctx, expiredParams); err == nil {
			t.Error("created a historical grant for a deleted role")
		}
		if _, err := pool.Exec(ctx, `UPDATE iam_bindings SET expires_at = NULL WHERE id = $1`, expired.ID); err == nil {
			t.Error("reactivated an expired grant for a deleted role")
		}
	})

	for _, grantFirst := range []bool{true, false} {
		name := "delete before granting"
		if grantFirst {
			name = "grant before deleting"
		}
		t.Run(name, func(t *testing.T) {
			roleID := createRole(t, name)
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			first, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer first.Rollback(context.Background())
			second, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer second.Rollback(context.Background())

			deleteRole := func(ctx context.Context) error { return iam.DeleteRole(ctx, admin, roleID) }
			createGrant := func(ctx context.Context) error {
				_, err := grant(ctx, roleID)
				return err
			}
			firstOp, secondOp := deleteRole, createGrant
			if grantFirst {
				firstOp, secondOp = createGrant, deleteRole
			}
			if err := firstOp(database.ContextWithTransaction(ctx, first)); err != nil {
				t.Fatal(err)
			}
			firstPID, secondPID := first.Conn().PgConn().PID(), second.Conn().PgConn().PID()
			done := make(chan error, 1)
			go func() { done <- secondOp(database.ContextWithTransaction(ctx, second)) }()
			defer func() {
				cancel()
				if done != nil {
					<-done
				}
			}()

			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			waiting := false
			for !waiting {
				select {
				case err := <-done:
					done = nil
					t.Fatalf("second operation finished without waiting for the role lock: %v", err)
				case <-ticker.C:
					if err := pool.QueryRow(ctx, `SELECT $1::int = ANY(pg_blocking_pids($2::int))`, int32(firstPID), int32(secondPID)).Scan(&waiting); err != nil {
						t.Fatal(err)
					}
				case <-ctx.Done():
					t.Fatal("second operation did not wait for the role lock")
				}
			}
			if err := first.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			err = <-done
			done = nil
			if grantFirst {
				if !errors.Is(err, iam.ErrRoleInUse) {
					t.Fatalf("expected deletion to fail with ErrRoleInUse, got %v", err)
				}
				if _, err := q.GetCustomRoleByID(ctx, roleID); err != nil {
					t.Fatalf("role with a committed grant was deleted: %v", err)
				}
			} else {
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Message != "IAM custom role "+roleID.String()+" does not exist" {
					t.Fatalf("expected grant for deleted role to fail, got %v", err)
				}
				if _, err := q.GetCustomRoleByID(ctx, roleID); !errors.Is(err, pgx.ErrNoRows) {
					t.Fatalf("expected role deletion to persist, got %v", err)
				}
			}
		})
	}
}

func TestSourceTaggedCoexistenceAndBootstrap(t *testing.T) {
	ctx, pool := startIAMTestDatabase(t)
	q := iamsql.New(pool)

	adminOne := seedTeamAndUser(t, ctx, pool, "", "admin1@example.com")
	adminTwo := seedTeamAndUser(t, ctx, pool, "", "admin2@example.com")

	// Bootstrap tenant admin is idempotent and audited.
	boot1, err := iam.BootstrapTenantAdmin(ctx, adminOne, "initial tenant setup")
	if err != nil {
		t.Fatalf("BootstrapTenantAdmin: %v", err)
	}
	boot2, err := iam.BootstrapTenantAdmin(ctx, adminOne, "initial tenant setup")
	if err != nil {
		t.Fatalf("BootstrapTenantAdmin rerun: %v", err)
	}
	if boot1.ID != boot2.ID {
		t.Errorf("BootstrapTenantAdmin not idempotent: %s != %s", boot1.ID, boot2.ID)
	}
	if len(boot1.GrantedPermissions) == 0 {
		t.Error("expected bootstrap binding to carry issued permissions")
	}

	// Add a MANUAL Tenant administrator binding on adminTwo.
	manual, err := q.CreateBinding(ctx, iamsql.CreateBindingParams{
		PrincipalKind:      string(iam.PrincipalUser),
		UserID:             &adminTwo,
		RoleID:             iam.RoleIDTenantAdmin,
		ScopeType:          string(iam.ScopeTenant),
		GrantedPermissions: []string{},
		Source:             string(iam.BindingSourceManual),
		IssuedByKind:       string(iam.PrincipalUser),
		IssuedByIdentity:   "admin1@example.com",
		IssuedByUserID:     &adminOne,
	})
	if err != nil {
		t.Fatalf("create manual binding: %v", err)
	}

	// Reconcile directory admin group with [adminOne, adminTwo] -> creates DIRECTORY_SYNC bindings alongside BOOTSTRAP/MANUAL.
	added, revoked, err := iam.ReconcileDirectoryAdminGroup(ctx, "google_admins", []uuid.UUID{adminOne, adminTwo})
	if err != nil {
		t.Fatalf("ReconcileDirectoryAdminGroup(both): %v", err)
	}
	if added != 2 || revoked != 0 {
		t.Errorf("got added=%d revoked=%d, want added=2 revoked=0", added, revoked)
	}

	// Remove adminTwo from directory group -> revokes ONLY DIRECTORY_SYNC binding; MANUAL binding stays active!
	added, revoked, err = iam.ReconcileDirectoryAdminGroup(ctx, "google_admins", []uuid.UUID{adminOne})
	if err != nil {
		t.Fatalf("ReconcileDirectoryAdminGroup(remove adminTwo): %v", err)
	}
	if added != 0 || revoked != 1 {
		t.Errorf("got added=%d revoked=%d, want added=0 revoked=1", added, revoked)
	}

	activeForTwo, err := q.ListAllActiveBindingsForUser(ctx, iamsql.ListAllActiveBindingsForUserParams{
		UserID:   &adminTwo,
		EvalTime: databaseTimestamp(time.Now()),
	})
	if err != nil {
		t.Fatalf("ListAllActiveBindingsForUser: %v", err)
	}
	if len(activeForTwo) != 1 || activeForTwo[0].ID != manual.ID {
		t.Fatalf("expected manual binding %s to remain active after directory sync revocation, got %+v", manual.ID, activeForTwo)
	}
}

func TestRepositoryIDFrozenOnFirstOIDCAndUserDeletionTrigger(t *testing.T) {
	ctx, pool := startIAMTestDatabase(t)
	q := iamsql.New(pool)

	teamSlug := slug.Slug("payments")
	uid := seedTeamAndUser(t, ctx, pool, teamSlug, "departing@example.com")

	if _, err := pool.Exec(ctx, `
		INSERT INTO team_repositories (team_slug, github_repository)
		VALUES ($1, 'nais/payments-app')
	`, teamSlug); err != nil {
		t.Fatalf("insert team_repository: %v", err)
	}

	repoName := "nais/payments-app"
	repoBinding, err := q.CreateBinding(ctx, iamsql.CreateBindingParams{
		PrincipalKind:        string(iam.PrincipalGitHubRepository),
		GithubRepositoryName: &repoName,
		RoleID:               iam.RoleIDGitHubRepository,
		ScopeType:            string(iam.ScopeTeam),
		ScopeTeamSlug:        &teamSlug,
		GrantedPermissions:   []string{},
		Source:               string(iam.BindingSourceLinkedRepository),
		SourceKey:            "team_repository",
		IssuedByKind:         string(iam.PrincipalSystem),
		IssuedByIdentity:     "system",
	})
	if err != nil {
		t.Fatalf("create unpinned repo binding: %v", err)
	}

	// First verified OIDC call pins repository_id.
	repos, err := repository.AuthenticateOIDC(ctx, "nais/payments-app", "1001")
	if err != nil {
		t.Fatalf("AuthenticateOIDC(1001): %v", err)
	}
	if err := iam.PinRepositoryID(ctx, "nais/payments-app", "1001"); err != nil {
		t.Fatalf("iam.PinRepositoryID(1001): %v", err)
	}
	if len(repos) != 1 || repos[0].RepositoryID == nil || *repos[0].RepositoryID != "1001" {
		t.Fatalf("expected pinned RepositoryID=1001, got %+v", repos)
	}

	// Spoofed/replaced repo with same name but different repository_id must be rejected.
	spoofed, err := repository.AuthenticateOIDC(ctx, "nais/payments-app", "9999")
	if err != nil {
		t.Fatalf("AuthenticateOIDC(9999): %v", err)
	}
	if len(spoofed) != 0 {
		t.Errorf("expected 0 repos for mismatched repository_id, got %+v", spoofed)
	}
	if err := iam.PinRepositoryID(ctx, "nais/payments-app", "9999"); err != nil {
		t.Fatalf("iam.PinRepositoryID(9999): %v", err)
	}
	pinnedBinding, err := q.GetBindingByID(ctx, repoBinding.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pinnedBinding.GithubRepositoryID == nil || *pinnedBinding.GithubRepositoryID != "1001" {
		t.Errorf("expected IAM binding to keep the originally verified repository ID, got %+v", pinnedBinding)
	}

	// Verify user deletion trigger records TEAM REMOVED activity log for active IAM bindings without duplicating user_roles.
	if _, err := pool.Exec(ctx, `INSERT INTO user_roles (user_id, role_name, target_team_slug) VALUES ($1, 'Team member', $2)`, uid, teamSlug); err != nil {
		t.Fatalf("insert user_role: %v", err)
	}
	if _, err := q.CreateBinding(ctx, iamsql.CreateBindingParams{
		PrincipalKind:      string(iam.PrincipalUser),
		UserID:             &uid,
		RoleID:             iam.RoleIDApplicationWriter,
		ScopeType:          string(iam.ScopeTeam),
		ScopeTeamSlug:      &teamSlug,
		GrantedPermissions: []string{},
		Source:             string(iam.BindingSourceManual),
		IssuedByKind:       string(iam.PrincipalSystem),
		IssuedByIdentity:   "system",
	}); err != nil {
		t.Fatalf("insert iam_binding for user: %v", err)
	}

	teamOnlyIAM := slug.Slug("iam-only-team")
	if _, err := pool.Exec(ctx, `INSERT INTO teams (slug, purpose, slack_channel) VALUES ($1, 'iam only', '#iam')`, teamOnlyIAM); err != nil {
		t.Fatalf("insert iam-only-team: %v", err)
	}
	if _, err := q.CreateBinding(ctx, iamsql.CreateBindingParams{
		PrincipalKind:      string(iam.PrincipalUser),
		UserID:             &uid,
		RoleID:             iam.RoleIDApplicationWriter,
		ScopeType:          string(iam.ScopeTeam),
		ScopeTeamSlug:      &teamOnlyIAM,
		GrantedPermissions: []string{},
		Source:             string(iam.BindingSourceManual),
		IssuedByKind:       string(iam.PrincipalSystem),
		IssuedByIdentity:   "system",
	}); err != nil {
		t.Fatalf("insert iam_binding for iam-only-team: %v", err)
	}

	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, uid); err != nil {
		t.Fatalf("delete user: %v", err)
	}

	rows, err := pool.Query(ctx, `
		SELECT team_slug::text
		FROM activity_log_entries
		WHERE action = 'REMOVED' AND resource_type = 'TEAM'
		ORDER BY team_slug ASC
	`)
	if err != nil {
		t.Fatalf("query activity_log_entries: %v", err)
	}
	defer rows.Close()
	var loggedTeams []string
	for rows.Next() {
		var ts string
		if err := rows.Scan(&ts); err != nil {
			t.Fatal(err)
		}
		loggedTeams = append(loggedTeams, ts)
	}
	slices.Sort(loggedTeams)
	wantTeams := []string{"iam-only-team", "payments"}
	if diff := cmp.Diff(wantTeams, loggedTeams); diff != "" {
		t.Errorf("user deletion trigger logged teams mismatch (-want +got):\n%s", diff)
	}
}
