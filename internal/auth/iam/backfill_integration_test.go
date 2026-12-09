//go:build integration_test

package iam_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/auth/middleware"
	"github.com/nais/api/internal/auth/middleware/github"
	"github.com/nais/api/internal/github/repository"
	"github.com/nais/api/internal/serviceaccount"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/team"
	"github.com/nais/api/internal/user"
	"github.com/nais/api/internal/workload/application"
	"github.com/nais/api/internal/workload/secret"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestBackfillIdempotencyAndIAMEnforcement(t *testing.T) {
	baseCtx, pool := startIAMTestDatabase(t)

	payments := slug.Slug("payments")
	adminID := seedTeamAndUser(t, baseCtx, pool, payments, "admin@example.com")
	ownerID := seedTeamAndUser(t, baseCtx, pool, payments, "owner@example.com")
	memberID := seedTeamAndUser(t, baseCtx, pool, payments, "member@example.com")
	unmappedID := seedTeamAndUser(t, baseCtx, pool, payments, "unmapped@example.com")
	scopedOnlyID := seedTeamAndUser(t, baseCtx, pool, "", "scopedonly@example.com")

	if _, err := pool.Exec(baseCtx, `UPDATE users SET admin = TRUE WHERE id = $1`, adminID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(baseCtx, `INSERT INTO roles (name, description) VALUES ('Legacy custom', 'unmapped test role')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(baseCtx, `
		INSERT INTO user_roles (user_id, role_name, target_team_slug)
		VALUES
			($1, 'Team owner', $4),
			($2, 'Team member', $4),
			($3, 'Legacy custom', $4)
	`, ownerID, memberID, unmappedID, payments); err != nil {
		t.Fatal(err)
	}

	var teamSAID, globalSAID uuid.UUID
	if err := pool.QueryRow(baseCtx, `INSERT INTO service_accounts (name, description, team_slug) VALUES ('pay-sa', 'team sa', $1) RETURNING id`, payments).Scan(&teamSAID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(baseCtx, `INSERT INTO service_accounts (name, description, team_slug) VALUES ('global-sa', 'global sa', NULL) RETURNING id`).Scan(&globalSAID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(baseCtx, `
		INSERT INTO service_account_roles (service_account_id, role_name)
		VALUES
			($1, 'Service account owner'),
			($2, 'Team creator')
	`, teamSAID, globalSAID); err != nil {
		t.Fatal(err)
	}

	if _, err := pool.Exec(baseCtx, `
		INSERT INTO team_repositories (team_slug, github_repository, github_repository_id)
		VALUES
			($1, 'nais/pinned-app', '7777'),
			($1, 'nais/unpinned-app', NULL)
	`, payments); err != nil {
		t.Fatal(err)
	}

	makeCtx := func(actor authz.AuthenticatedUser) context.Context {
		return authz.ContextWithActor(baseCtx, actor, nil)
	}

	memberActor := &user.User{UUID: memberID, Email: "member@example.com"}
	adminActor := &user.User{UUID: adminID, Email: "admin@example.com", Admin: true}
	scopedActor := &user.User{UUID: scopedOnlyID, Email: "scopedonly@example.com"}

	// Roster grants are already active before backfill runs.
	appUpdCheck, _ := iam.UpdateResourceCheck(application.PermissionUpdate, payments, "dev", application.TargetKindApplication, "checkout", nil, nil, "1")
	if _, err := iam.Check(makeCtx(memberActor), appUpdCheck); err != nil {
		t.Fatalf("expected roster grant to allow update before backfill: %v", err)
	}
	if _, err := iam.Check(makeCtx(adminActor), appUpdCheck); !errors.Is(err, iam.ErrPermissionDenied) {
		t.Fatalf("legacy admin flag must not authorize before its IAM grant exists: %v", err)
	}

	// Run initial backfill!
	report1, err := iam.BackfillFromLegacy(baseCtx, pool)
	if err != nil {
		t.Fatalf("BackfillFromLegacy #1: %v", err)
	}
	if report1.AdminsSynced != 1 || report1.UserBindingsCreated != 0 || report1.SABindingsCreated != 2 || report1.RepoBindingsCreated != 2 {
		t.Errorf("unexpected initial backfill counts: %+v", report1)
	}
	if len(report1.UnmappedIdentities) != 1 {
		t.Errorf("expected 1 unmapped identity (Legacy custom), got %+v", report1.UnmappedIdentities)
	}
	if diff := cmp.Diff([]string{"payments:nais/unpinned-app"}, report1.UnpinnedRepositories); diff != "" {
		t.Errorf("UnpinnedRepositories mismatch (-want +got):\n%s", diff)
	}

	// Rerun backfill immediately -> 100% idempotent (0 created, 0 revoked)!
	report2, err := iam.BackfillFromLegacy(baseCtx, pool)
	if err != nil {
		t.Fatalf("BackfillFromLegacy #2: %v", err)
	}
	if report2.AdminsSynced != 0 || report2.AdminsRevoked != 0 ||
		report2.UserBindingsCreated != 0 || report2.UserBindingsRevoked != 0 ||
		report2.SABindingsCreated != 0 || report2.SABindingsRevoked != 0 ||
		report2.RepoBindingsCreated != 0 || report2.RepoBindingsRevoked != 0 {
		t.Errorf("expected zero changes on idempotent rerun, got %+v", report2)
	}

	if _, err := iam.Check(makeCtx(memberActor), appUpdCheck); err != nil {
		t.Fatalf("member app update failed: %v", err)
	}
	if _, err := iam.Check(makeCtx(adminActor), appUpdCheck); err != nil {
		t.Fatalf("admin app update failed: %v", err)
	}
	secReadCheck, _ := iam.ExistingResourceCheck(secret.PermissionReadValues, payments, "dev", secret.TargetKindSecret, "s", nil, "1")
	if _, err := iam.Check(makeCtx(adminActor), secReadCheck); !errors.Is(err, iam.ErrPermissionDenied) {
		t.Fatalf("admin must have a separate secret-value grant, got %v", err)
	}
	globalSAActor := &serviceaccount.ServiceAccount{UUID: globalSAID, Name: "global-sa"}
	if _, err := iam.Check(makeCtx(globalSAActor), iam.TenantTargetCheck(team.PermissionCreate)); err != nil {
		t.Fatalf("global SA create team failed: %v", err)
	}
	repoActor := &middleware.GitHubRepoActor{
		RepositoryName: "nais/pinned-app",
		TeamSlugs:      []slug.Slug{payments},
		Claims: github.GitHubActorClaims{
			Repository:   "nais/pinned-app",
			RepositoryID: "7777",
		},
	}
	app := &unstructured.Unstructured{}
	app.SetAPIVersion("nais.io/v1alpha1")
	app.SetKind("Application")
	app.SetName("checkout")
	appCreateCheck, err := iam.ResolveApplyCheck(payments, "dev", nil, app)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := iam.Check(makeCtx(repoActor), appCreateCheck); err != nil {
		t.Fatalf("repo apply check failed: %v", err)
	}

	devCond := `resource.environment == "dev"`
	ownerPrincipal := iam.UserPrincipal(ownerID, "owner@example.com")
	scopedPrincipal := iam.UserPrincipal(scopedOnlyID, "scopedonly@example.com")
	if _, err := iam.GrantBinding(baseCtx, ownerPrincipal, iam.GrantBindingInput{
		Principal:    scopedPrincipal,
		RoleID:       iam.RoleIDApplicationWriter,
		ScopeType:    iam.ScopeTeam,
		TeamSlug:     &payments,
		ConditionCEL: &devCond,
	}); err != nil {
		t.Fatalf("grant manual scoped binding: %v", err)
	}

	if _, err := iam.Check(makeCtx(scopedActor), appUpdCheck); err != nil {
		t.Fatalf("expected IAM-only grant to authorize the update: %v", err)
	}

	// Simulate concurrent/subsequent legacy mutations: remove member, demote admin, unlink pinned-app, pin unpinned-app!
	if _, err := pool.Exec(baseCtx, `DELETE FROM user_roles WHERE user_id = $1`, memberID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(baseCtx, `UPDATE users SET admin = FALSE WHERE id = $1`, adminID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(baseCtx, `DELETE FROM team_repositories WHERE github_repository = 'nais/pinned-app'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(baseCtx, `UPDATE team_repositories SET github_repository_id = '8888' WHERE github_repository = 'nais/unpinned-app'`); err != nil {
		t.Fatal(err)
	}

	report3, err := iam.BackfillFromLegacy(baseCtx, pool)
	if err != nil {
		t.Fatalf("BackfillFromLegacy #3: %v", err)
	}
	if report3.AdminsRevoked != 1 || report3.UserBindingsRevoked != 0 || report3.RepoBindingsRevoked != 1 || report3.RepoBindingsUpdated != 1 {
		t.Errorf("unexpected reconciliation counts on rerun #3: %+v", report3)
	}

	// Verify MANUAL scopedOnlyActor binding was NOT touched by backfill reconciliation!
	enforceCtx := baseCtx
	if err := iam.AuthorizePrincipal(enforceCtx, scopedPrincipal, appUpdCheck); err != nil {
		t.Errorf("expected MANUAL scoped binding to survive backfill reconciliation: %v", err)
	}
	// Removing the roster membership removed its grants without a personal binding to reconcile.
	if err := iam.AuthorizePrincipal(enforceCtx, iam.UserPrincipal(memberID, "member@example.com"), appUpdCheck); err == nil {
		t.Error("expected removed legacy member to lose IAM access after reconciliation")
	}

	if _, err := pool.Exec(baseCtx, `UPDATE team_repositories SET github_repository_id = '9999' WHERE github_repository = 'nais/unpinned-app'`); err != nil {
		t.Fatal(err)
	}
	report4, err := iam.BackfillFromLegacy(baseCtx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if report4.RepoBindingsCreated != 1 || report4.RepoBindingsRevoked != 1 || report4.RepoBindingsUpdated != 0 {
		t.Errorf("expected replacement to revoke and recreate one binding, got %+v", report4)
	}
	oldRepo := iam.GitHubRepositoryPrincipal("nais/unpinned-app", "8888")
	newRepo := iam.GitHubRepositoryPrincipal("nais/unpinned-app", "9999")
	if err := iam.AuthorizePrincipal(enforceCtx, oldRepo, appCreateCheck); !errors.Is(err, iam.ErrPermissionDenied) {
		t.Errorf("expected old repository ID to be denied, got %v", err)
	}
	if err := iam.AuthorizePrincipal(enforceCtx, newRepo, appCreateCheck); err != nil {
		t.Errorf("expected replacement repository ID to be allowed, got %v", err)
	}
	report5, err := iam.BackfillFromLegacy(baseCtx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if report5.RepoBindingsCreated != 0 || report5.RepoBindingsRevoked != 0 || report5.RepoBindingsUpdated != 0 {
		t.Errorf("expected the replacement to be idempotent, got %+v", report5)
	}

	t.Run("repository link changes take effect without backfill", func(t *testing.T) {
		ctx := activitylog.NewLoaderContext(makeCtx(&user.User{UUID: ownerID, Email: "owner@example.com"}), pool)
		const name, id = "nais/new-app", "4242"
		if _, err := repository.AddToTeam(ctx, repository.AddRepositoryToTeamInput{TeamSlug: payments, RepositoryName: name}); err != nil {
			t.Fatal(err)
		}
		if repos, err := repository.AuthenticateOIDC(ctx, name, id); err != nil || len(repos) != 1 {
			t.Fatalf("expected a verified repository link, got %v, %v", repos, err)
		}
		principal := iam.GitHubRepositoryPrincipal(name, id)
		if err := iam.AuthorizePrincipal(ctx, principal, appCreateCheck); err != nil {
			t.Fatalf("newly linked repository must have deploy access: %v", err)
		}
		if err := repository.RemoveFromTeam(ctx, repository.RemoveRepositoryFromTeamInput{TeamSlug: payments, RepositoryName: name}); err != nil {
			t.Fatal(err)
		}
		if err := iam.AuthorizePrincipal(ctx, principal, appCreateCheck); !errors.Is(err, iam.ErrPermissionDenied) {
			t.Fatalf("unlinking must revoke deploy access immediately: %v", err)
		}
	})
}
