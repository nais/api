//go:build integration_test

package iam_test

import (
	"database/sql"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/grpc/grpcteam/grpcteamsql"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/team"
	"github.com/nais/api/internal/user/usersql"
	"github.com/nais/api/internal/workload/application"
	"github.com/nais/api/internal/workload/secret"
	"github.com/pressly/goose/v3"
)

func TestRosterGrantAudiences(t *testing.T) {
	ctx, pool := startIAMTestDatabase(t)
	payments, billing := slug.Slug("payments"), slug.Slug("billing")
	newUser := func(team slug.Slug, email string) iam.Principal {
		return iam.UserPrincipal(seedTeamAndUser(t, ctx, pool, team, email), email)
	}
	owner := newUser(payments, "owner@example.com")
	member := newUser(billing, "member@example.com")
	viewer := newUser("", "viewer@example.com")
	outsider := newUser("", "outsider@example.com")
	if _, err := pool.Exec(ctx, `INSERT INTO user_roles (user_id, target_team_slug, role_name)
		VALUES ($1, $4, 'Team owner'), ($2, $4, 'Team member'), ($3, $4, 'Team viewer'), ($2, $5, 'Team owner')`,
		owner.UserID, member.UserID, viewer.UserID, payments, billing); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE teams SET google_group_email = 'payments@example.com' WHERE slug = $1`, payments); err != nil {
		t.Fatal(err)
	}
	write, err := iam.TeamTargetCheck(team.PermissionUpdate, payments, team.TargetKindTeam, payments.String())
	if err != nil {
		t.Fatal(err)
	}
	read, err := iam.ExistingResourceCheck(secret.PermissionReadValues, payments, "dev", secret.TargetKindSecret, "secret", nil, "1")
	if err != nil {
		t.Fatal(err)
	}
	authorize := func(p iam.Principal, req iam.CheckRequest, allowed bool) {
		t.Helper()
		err := iam.AuthorizePrincipal(ctx, p, req)
		if (allowed && err != nil) || (!allowed && !errors.Is(err, iam.ErrPermissionDenied)) {
			t.Errorf("%s: %s allowed=%v, got %v", p.Identity, req.Permission, allowed, err)
		}
	}
	authorize(owner, write, true)
	authorize(member, write, true)
	authorize(viewer, write, false)
	authorize(outsider, write, false)
	authorize(owner, read, true)
	authorize(member, read, false)
	authorize(viewer, read, false)
	authorize(outsider, read, false)

	scope := iam.RecipientGrantScope{Audience: iam.AudienceTeamMembers, Scope: iam.ScopeTeam, Team: &payments}
	current, err := iam.ListRecipientGrants(ctx, owner, scope)
	if err != nil || len(current.Bindings) != 1 || !(&iam.AccessGrant{Binding: current.Bindings[0]}).Managed() {
		t.Fatalf("expected managed Editor grant only: %+v, %v", current, err)
	}
	desired := []iam.DesiredGrant{{RoleID: iam.RoleIDSecretValueViewer}}
	if _, err := iam.SetRecipientGrants(ctx, member, scope, current.Revision, "", desired); !errors.Is(err, iam.ErrGrantManagementDenied) {
		t.Errorf("member should not manage audience grants: %v", err)
	}
	if _, err := iam.SetRecipientGrants(ctx, owner, scope, current.Revision, "", []iam.DesiredGrant{{RoleID: iam.RoleIDGrantAdmin}}); !errors.Is(err, iam.ErrInvalidTarget) {
		t.Errorf("administration roles must not be grantable to audiences: %v", err)
	}
	updated, err := iam.SetRecipientGrants(ctx, owner, scope, current.Revision, "", desired)
	if err != nil {
		t.Fatal(err)
	}
	authorize(member, read, true)
	authorize(viewer, read, false)
	if _, err := iam.SetRecipientGrants(ctx, owner, scope, updated.Revision, "member secret viewing disabled", nil); err != nil {
		t.Fatal(err)
	}
	authorize(member, read, false)
	authorize(owner, read, true)
	authorize(member, write, true)

	// All-users grants do not leak across teams or apply to nonhuman principals.
	if _, err := iam.GrantBinding(ctx, owner, iam.GrantBindingInput{
		Audience: iam.AudienceAllUsers, ScopeType: iam.ScopeTeam, TeamSlug: &payments, RoleID: iam.RoleIDApplicationWriter,
	}); err != nil {
		t.Fatal(err)
	}
	app, err := iam.CreateResourceCheck(application.PermissionCreate, payments, "dev", application.TargetKindApplication, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	authorize(outsider, app, true)
	authorize(viewer, app, true)
	authorize(iam.ServiceAccountPrincipal(uuid.New(), "service-account"), app, false)
	authorize(iam.GitHubRepositoryPrincipal("example/repo", "123"), app, false)
	otherApp, err := iam.CreateResourceCheck(application.PermissionCreate, billing, "dev", application.TargetKindApplication, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	authorize(outsider, otherApp, false)

	admin := newUser("", "admin@example.com")
	if _, err := iam.BootstrapTenantAdmin(ctx, admin.UserID, "test setup"); err != nil {
		t.Fatal(err)
	}
	if _, err := iam.GrantBinding(ctx, admin, iam.GrantBindingInput{
		Audience: iam.AudienceTeamMembers, ScopeType: iam.ScopeTenant, RoleID: iam.RoleIDTeamCreator,
	}); !errors.Is(err, iam.ErrInvalidTarget) {
		t.Errorf("team-specific audiences require a team: %v", err)
	}
	naisUser := newUser("", "external@example.com")
	if _, err := pool.Exec(ctx, `UPDATE users SET source = 'NAIS' WHERE id = $1`, naisUser.UserID); err != nil {
		t.Fatal(err)
	}
	createTeam := iam.TenantTargetCheck(team.PermissionCreate)
	authorize(naisUser, createTeam, false)
	if _, err := iam.GrantBinding(ctx, admin, iam.GrantBindingInput{
		Audience: iam.AudienceAllUsers, ScopeType: iam.ScopeTenant, RoleID: iam.RoleIDTeamCreator,
	}); err != nil {
		t.Fatal(err)
	}
	authorize(naisUser, createTeam, true)
	authorize(iam.ServiceAccountPrincipal(uuid.New(), "service-account"), createTeam, false)

	if _, err := pool.Exec(ctx, `UPDATE user_roles SET role_name = 'Team viewer' WHERE user_id = $1 AND target_team_slug = $2`,
		member.UserID, payments); err != nil {
		t.Fatal(err)
	}
	authorize(member, write, false)
	groups, err := usersql.New(pool).ListGCPGroupsForUser(ctx, member.UserID)
	if err != nil || slices.Contains(groups, "payments@example.com") {
		t.Errorf("Viewer must not inherit the team impersonation group: %v, %v", groups, err)
	}
	external := grpcteamsql.New(pool)
	members, err := external.ListMembers(ctx, grpcteamsql.ListMembersParams{TeamSlug: payments, Limit: 10})
	if err != nil || len(members) != 1 || members[0].ID != owner.UserID {
		t.Errorf("external membership should only include the Owner: %v, %v", members, err)
	}
	teams, err := external.ListForUserByEmail(ctx, grpcteamsql.ListForUserByEmailParams{Email: member.Identity, Limit: 10})
	if err != nil || len(teams) != 1 || teams[0].Slug != billing {
		t.Errorf("external teams should not include Viewer membership: %v, %v", teams, err)
	}
}

func TestTenantUserGrantReplacesPersonalDefaults(t *testing.T) {
	ctx, pool := startIAMTestDatabase(t)
	db, err := sql.Open("pgx", pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := goose.DownToContext(ctx, db, "migrations", 91); err != nil {
		t.Fatal(err)
	}
	newUser := func(email string) iam.Principal {
		return iam.UserPrincipal(seedTeamAndUser(t, ctx, pool, "", email), email)
	}
	admin := newUser("admin@example.com")
	legacy := newUser("legacy@example.com")
	explicit := newUser("explicit@example.com")
	external := newUser("external@example.com")
	if _, err := pool.Exec(ctx, `UPDATE users SET source = 'NAIS' WHERE id = $1`, external.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO user_roles (user_id, role_name) VALUES ($1, 'Team creator')`, legacy.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := iam.BootstrapTenantAdmin(ctx, admin.UserID, "test setup"); err != nil {
		t.Fatal(err)
	}
	if _, err := iam.GrantBinding(ctx, admin, iam.GrantBindingInput{
		Principal: explicit, ScopeType: iam.ScopeTenant, RoleID: iam.RoleIDTeamCreator,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO iam_bindings
		(principal_kind, user_id, role_id, granted_permissions, scope_type, source, source_key, issued_by_kind, issued_by_identity)
		VALUES ('USER', $1, $2, ARRAY['teams.create'], 'TENANT', 'MIGRATION_BACKFILL', 'legacy_user_roles', 'SYSTEM', 'usersync')`,
		legacy.UserID, iam.RoleIDTeamCreator); err != nil {
		t.Fatal(err)
	}

	if err := goose.UpContext(ctx, db, "migrations"); err != nil {
		t.Fatal(err)
	}
	future := newUser("future@example.com")
	if _, err := pool.Exec(ctx, `UPDATE users SET source = 'TENANT' WHERE id = $1`, future.UserID); err != nil {
		t.Fatal(err)
	}
	createTeam := iam.TenantTargetCheck(team.PermissionCreate)
	check := func(principal iam.Principal, allowed bool) {
		t.Helper()
		err := iam.AuthorizePrincipal(ctx, principal, createTeam)
		if (allowed && err != nil) || (!allowed && !errors.Is(err, iam.ErrPermissionDenied)) {
			t.Errorf("%s: create team allowed=%v, got %v", principal.Identity, allowed, err)
		}
	}
	check(legacy, true)
	check(future, true)
	check(external, false)
	check(iam.ServiceAccountPrincipal(uuid.New(), "automation"), false)
	check(iam.GitHubRepositoryPrincipal("example/repo", "123"), false)

	scope := iam.RecipientGrantScope{Audience: iam.AudienceTenantUsers, Scope: iam.ScopeTenant}
	current, err := iam.ListRecipientGrants(ctx, admin, scope)
	if err != nil || len(current.Bindings) != 1 || current.Bindings[0].RoleID != iam.RoleIDTeamCreator || (&iam.AccessGrant{Binding: current.Bindings[0]}).Managed() {
		t.Fatalf("expected one editable Team creator grant for tenant users, got %+v, %v", current, err)
	}
	updated, err := iam.SetRecipientGrants(ctx, admin, scope, current.Revision, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if report, err := iam.BackfillFromLegacy(ctx, pool); err != nil || report.UserBindingsCreated != 0 {
		t.Fatalf("legacy reconciliation must not recreate personal grants: %+v, %v", report, err)
	}
	check(legacy, false)
	check(future, false)
	check(explicit, true)

	if _, err := iam.SetRecipientGrants(ctx, admin, scope, updated.Revision, "", []iam.DesiredGrant{{RoleID: iam.RoleIDTeamCreator}}); err != nil {
		t.Fatal(err)
	}
	check(future, true)
	check(external, false)
}

func TestRosterGrantMigrationPreservesExistingSecretAccess(t *testing.T) {
	ctx, pool := startIAMTestDatabase(t)
	db, err := sql.Open("pgx", pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := goose.DownToContext(ctx, db, "migrations", 89); err != nil {
		t.Fatal(err)
	}
	payments := slug.Slug("payments")
	member := iam.UserPrincipal(seedTeamAndUser(t, ctx, pool, payments, "member@example.com"), "member@example.com")
	if _, err := pool.Exec(ctx, `INSERT INTO user_roles (user_id, target_team_slug, role_name) VALUES ($1, $2, 'Team member')`, member.UserID, payments); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO iam_bindings
		(principal_kind, user_id, role_id, granted_permissions, scope_type, scope_team_slug, source, source_key, issued_by_kind, issued_by_identity)
		VALUES ('USER', $1, $2, ARRAY['secrets.read_values'], 'TEAM', $3, 'MIGRATION_BACKFILL', 'legacy_user_roles', 'SYSTEM', 'migration-backfill')`,
		member.UserID, iam.RoleIDTeamMember, payments); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpContext(ctx, db, "migrations"); err != nil {
		t.Fatal(err)
	}
	read, err := iam.ExistingResourceCheck(secret.PermissionReadValues, payments, "dev", secret.TargetKindSecret, "secret", nil, "1")
	if err != nil {
		t.Fatal(err)
	}
	if err := iam.AuthorizePrincipal(ctx, member, read); err != nil {
		t.Errorf("existing member should retain access through the new team grant: %v", err)
	}
	var active int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM iam_bindings WHERE user_id = $1 AND revoked_at IS NULL`, member.UserID).Scan(&active); err != nil || active != 0 {
		t.Errorf("personal roster grants should be retired: count=%d, err=%v", active, err)
	}
}
