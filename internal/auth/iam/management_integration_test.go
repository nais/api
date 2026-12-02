//go:build integration_test

package iam_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/team"
	"github.com/nais/api/internal/workload/application"
	"github.com/nais/api/internal/workload/secret"
)

func TestSetRecipientGrants(t *testing.T) {
	ctx, pool := startIAMTestDatabase(t)
	payments := slug.Slug("payments")
	adminID := seedTeamAndUser(t, ctx, pool, payments, "admin@example.com")
	recipientID := seedTeamAndUser(t, ctx, pool, "", "recipient@example.com")
	ownerID := seedTeamAndUser(t, ctx, pool, "", "owner@example.com")
	managerID := seedTeamAndUser(t, ctx, pool, "", "manager@example.com")
	admin := iam.UserPrincipal(adminID, "admin@example.com")
	recipient := iam.UserPrincipal(recipientID, "recipient@example.com")
	owner := iam.UserPrincipal(ownerID, "owner@example.com")
	manager := iam.UserPrincipal(managerID, "manager@example.com")
	if _, err := iam.BootstrapTenantAdmin(ctx, adminID, "initial setup"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO user_roles (user_id, role_name, target_team_slug)
		VALUES ($1, 'Team member', $3), ($2, 'Team owner', $3)`, recipientID, ownerID, payments); err != nil {
		t.Fatal(err)
	}
	if _, err := iam.GrantBinding(ctx, admin, iam.GrantBindingInput{
		Principal: recipient, RoleID: iam.RoleIDJobWriter, ScopeType: iam.ScopeTenant,
	}); err != nil {
		t.Fatal(err)
	}
	scope := iam.RecipientGrantScope{Principal: recipient, Scope: iam.ScopeTeam, Team: &payments}
	read := func() *iam.RecipientGrants {
		t.Helper()
		result, err := iam.ListRecipientGrants(ctx, admin, scope)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	initial := read()
	selections := []iam.DesiredGrant{{RoleID: iam.RoleIDApplicationWriter}, {RoleID: iam.RoleIDSecretWriter}}
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := iam.SetRecipientGrants(ctx, admin, scope, initial.Revision, "", selections)
			errs <- err
		}()
	}
	successes, conflicts := 0, 0
	for range 2 {
		switch err := <-errs; {
		case err == nil:
			successes++
		case errors.Is(err, iam.ErrBindingChanged):
			conflicts++
		default:
			t.Fatal(err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("concurrent saves: got %d success(es), %d conflict(s)", successes, conflicts)
	}
	saved := read()
	if len(saved.Bindings) != 2 || saved.Revision == initial.Revision {
		t.Fatalf("expected two new manual grants: %+v", saved)
	}
	if _, err := iam.BackfillFromLegacy(ctx, pool); err != nil {
		t.Fatal(err)
	}
	withLegacy := read()
	if withLegacy.Revision == saved.Revision || len(withLegacy.Bindings) != 3 {
		t.Fatalf("the backfilled Editor did not become part of the editable grant set: %+v", withLegacy)
	}
	if _, err := iam.SetRecipientGrants(ctx, admin, scope, saved.Revision, "stale", nil); !errors.Is(err, iam.ErrBindingChanged) {
		t.Fatalf("expected the new backfilled grant to invalidate an older save: %v", err)
	}
	saved = withLegacy
	var appGrant, editorGrant *iam.Binding
	for _, binding := range saved.Bindings {
		switch binding.RoleID {
		case iam.RoleIDApplicationWriter:
			appGrant = binding
		case iam.RoleIDTeamMember:
			editorGrant = binding
		}
	}
	if appGrant == nil || editorGrant == nil || (&iam.AccessGrant{Binding: editorGrant}).Managed() {
		t.Fatalf("expected the application and backfilled Editor grants to be editable: %+v", saved)
	}
	if _, err := iam.GrantBinding(ctx, owner, iam.GrantBindingInput{
		Principal: manager, ScopeType: iam.ScopeTeam, TeamSlug: &payments, RoleID: iam.RoleIDGrantAdmin,
	}); err != nil {
		t.Fatal(err)
	}
	ownerScope := iam.RecipientGrantScope{Principal: owner, Scope: iam.ScopeTeam, Team: &payments}
	ownerGrants, err := iam.ListRecipientGrants(ctx, manager, ownerScope)
	if err != nil {
		t.Fatal(err)
	}
	if len(ownerGrants.Bindings) != 1 || (&iam.AccessGrant{Binding: ownerGrants.Bindings[0]}).Managed() {
		t.Fatalf("expected a backfilled Owner grant that is not source-managed: %+v", ownerGrants)
	}
	if _, err := iam.SetRecipientGrants(ctx, manager, ownerScope, ownerGrants.Revision, "remove owner", nil); !errors.Is(err, iam.ErrGrantManagementDenied) {
		t.Fatalf("an ordinary grant administrator should not revoke Owners: %v", err)
	}
	managedScope := iam.RecipientGrantScope{Principal: admin, Scope: iam.ScopeTenant}
	managed, err := iam.ListRecipientGrants(ctx, admin, managedScope)
	if err != nil {
		t.Fatal(err)
	}
	if len(managed.Bindings) != 1 || !(&iam.AccessGrant{Binding: managed.Bindings[0]}).Managed() {
		t.Fatalf("the bootstrap administrator grant should still be managed: %+v", managed)
	}
	if got, err := iam.SetRecipientGrants(ctx, admin, managedScope, managed.Revision, "", nil); err != nil ||
		got.Revision != managed.Revision || len(got.Bindings) != 1 || got.Bindings[0].ID != managed.Bindings[0].ID {
		t.Fatalf("omitting the bootstrap grant should leave it intact: %+v, %v", got, err)
	}

	auditCount := func() int {
		t.Helper()
		var count int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM iam_audit_entries WHERE scope_team_slug = $1`, payments).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	audits := auditCount()
	failed := []iam.DesiredGrant{{RoleID: iam.RoleIDConfigWriter}, {RoleID: iam.RoleIDTenantAdmin}}
	if _, err := iam.SetRecipientGrants(ctx, admin, scope, saved.Revision, "replacement", failed); !errors.Is(err, iam.ErrRoleVisibility) {
		t.Fatalf("expected the invalid role to fail the save: %v", err)
	}
	if got := read(); got.Revision != saved.Revision || len(got.Bindings) != len(saved.Bindings) {
		t.Errorf("failed save changed the grants: %v", got)
	}
	if count := auditCount(); count != audits {
		t.Errorf("failed save changed the audit log: got %d entries, want %d", count, audits)
	}
	var activities int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM activity_log_entries WHERE resource_type = 'ACCESS_GRANT' AND team_slug = $1`,
		payments).Scan(&activities); err != nil || activities != 2 {
		t.Errorf("expected only the two successful grant additions in the activity log: count=%d, err=%v", activities, err)
	}

	condition := `resource.environment == "dev"`
	updated, err := iam.SetRecipientGrants(ctx, manager, scope, saved.Revision, "no longer needed", []iam.DesiredGrant{
		{BindingID: &appGrant.ID, RoleID: appGrant.RoleID},
		{BindingID: &editorGrant.ID, RoleID: editorGrant.RoleID, Condition: &condition},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Bindings) != 2 || !slices.ContainsFunc(updated.Bindings, func(b *iam.Binding) bool {
		return b.ID == appGrant.ID && b.Revision == appGrant.Revision
	}) || !slices.ContainsFunc(updated.Bindings, func(b *iam.Binding) bool {
		return b.ID == editorGrant.ID && b.Source == iam.BindingSourceManual && b.ConditionCEL != nil && *b.ConditionCEL == condition
	}) {
		t.Errorf("expected the unchanged application grant and the restricted Editor grant: %+v", updated)
	}
	if got, err := iam.SetRecipientGrants(ctx, admin, ownerScope, ownerGrants.Revision, "owner rotated", nil); err != nil || len(got.Bindings) != 0 {
		t.Fatalf("an authorized administrator should be able to revoke a backfilled Owner: %+v, %v", got, err)
	}
	var legacyRoles int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM user_roles WHERE target_team_slug = $1 AND user_id IN ($2, $3)`,
		payments, recipientID, ownerID).Scan(&legacyRoles); err != nil || legacyRoles != 0 {
		t.Fatalf("edited and revoked grants must not confer legacy access: count=%d, err=%v", legacyRoles, err)
	}
	if report, err := iam.BackfillFromLegacy(ctx, pool); err != nil || report.UserBindingsCreated != 0 || report.UserBindingsRevoked != 0 {
		t.Fatalf("backfill reimported or revoked an IAM-controlled grant: %+v, %v", report, err)
	}
	if got := read(); got.Revision != updated.Revision {
		t.Errorf("backfill changed the edited grant set: %+v", got)
	}
	tenant, err := iam.ListRecipientGrants(ctx, admin, iam.RecipientGrantScope{Principal: recipient, Scope: iam.ScopeTenant})
	if err != nil || len(tenant.Bindings) != 1 {
		t.Errorf("team save changed tenant grants: result=%v, err=%v", tenant, err)
	}
}

func TestTenantGrantsApplyToTeams(t *testing.T) {
	ctx, pool := startIAMTestDatabase(t)
	payments, billing := slug.Slug("payments"), slug.Slug("billing")
	newUser := func(team slug.Slug, email string) iam.Principal {
		return iam.UserPrincipal(seedTeamAndUser(t, ctx, pool, team, email), email)
	}
	admin := newUser("", "tenant-admin@example.com")
	owner := newUser("", "all-teams-owner@example.com")
	editor := newUser("", "all-teams-editor@example.com")
	manager := newUser("", "tenant-grants@example.com")
	legacy := newUser("", "legacy-editor@example.com")
	recipient := newUser(payments, "team-recipient@example.com")

	if _, err := iam.BootstrapTenantAdmin(ctx, admin.UserID, "initial setup"); err != nil {
		t.Fatal(err)
	}
	grant := func(actor, principal iam.Principal, roleID uuid.UUID, scope iam.ScopeType, teamSlug *slug.Slug) (*iam.Binding, error) {
		return iam.GrantBinding(ctx, actor, iam.GrantBindingInput{
			Principal: principal, RoleID: roleID, ScopeType: scope, TeamSlug: teamSlug,
		})
	}
	if _, err := grant(admin, manager, iam.RoleIDGrantAdmin, iam.ScopeTenant, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := grant(manager, editor, iam.RoleIDTeamMember, iam.ScopeTenant, nil); !errors.Is(err, iam.ErrGrantManagementDenied) {
		t.Errorf("tenant grant administrator issued a tenant Editor grant: %v", err)
	}
	if _, err := grant(admin, admin, iam.RoleIDTeamOwner, iam.ScopeTenant, nil); !errors.Is(err, iam.ErrGrantManagementDenied) {
		t.Errorf("tenant administrator appointed themselves as Owner across all teams: %v", err)
	}
	if _, err := grant(admin, recipient, iam.RoleIDGitHubRepository, iam.ScopeTeam, &payments); !errors.Is(err, iam.ErrManagedBinding) {
		t.Errorf("manually granted repository deployment role: %v", err)
	}

	if _, err := grant(admin, owner, iam.RoleIDTeamOwner, iam.ScopeTenant, nil); err != nil {
		t.Fatal(err)
	}
	editorBinding, err := grant(admin, editor, iam.RoleIDTeamMember, iam.ScopeTenant, nil)
	if err != nil {
		t.Fatal(err)
	}
	mixedRole, err := iam.CreateRole(ctx, admin, iam.CreateRoleInput{
		OwnerScope: iam.RoleOwnerTenant, Name: "Team creator and secret reader",
		Permissions: []iam.Permission{team.PermissionCreate, secret.PermissionReadValues},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := grant(admin, recipient, mixedRole.ID, iam.ScopeTenant, nil); err != nil {
		t.Fatal(err)
	}
	if err := iam.AuthorizePrincipal(ctx, recipient, iam.TenantTargetCheck(team.PermissionCreate)); err != nil {
		t.Errorf("tenant grant did not confer its tenant-only permission: %v", err)
	}
	newUser(billing, "future-team-user@example.com")

	if _, err := pool.Exec(ctx, `INSERT INTO user_roles (user_id, role_name) VALUES ($1, 'Team member')`, legacy.UserID); err != nil {
		t.Fatal(err)
	}
	if report, err := iam.BackfillFromLegacy(ctx, pool); err != nil || report.UserBindingsCreated != 1 {
		t.Fatalf("seed legacy tenant grant: report=%+v, err=%v", report, err)
	}

	for _, target := range []slug.Slug{payments, billing} {
		read, err := iam.ExistingResourceCheck(secret.PermissionReadValues, target, "dev", secret.TargetKindSecret, "example", nil, "1")
		if err != nil {
			t.Fatal(err)
		}
		for _, principal := range []iam.Principal{owner, editor} {
			decisions, err := iam.EvaluateBatch(ctx, principal, []iam.CheckRequest{read, iam.TenantTargetCheck(iam.PermissionIAMBindingsRead)})
			if err != nil {
				t.Fatal(err)
			}
			if !decisions[0].Allowed || decisions[1].Allowed {
				t.Errorf("%s: expected secret access to %s but no tenant grant access, got %v", principal.Identity, target, decisions)
			}
			if direct, err := iam.IsDirectTeamMember(ctx, principal, target); err != nil || direct {
				t.Errorf("%s: tenant grant changed direct membership in %s, direct=%v, err=%v", principal.Identity, target, direct, err)
			}
		}
		if err := iam.AuthorizePrincipal(ctx, recipient, read); err != nil {
			t.Errorf("tenant grant did not confer its team-only permission for %s: %v", target, err)
		}
		if err := iam.AuthorizePrincipal(ctx, legacy, read); !errors.Is(err, iam.ErrPermissionDenied) {
			t.Errorf("existing tenant Editor binding gained secret access to %s: %v", target, err)
		}
		manageRoster, err := iam.TeamTargetCheck(team.PermissionMembersManage, target, team.TargetKindTeam, target.String())
		if err != nil {
			t.Fatal(err)
		}
		if err := iam.AuthorizePrincipal(ctx, owner, manageRoster); err != nil {
			t.Errorf("Owner cannot manage team %s: %v", target, err)
		}
		if err := iam.AuthorizePrincipal(ctx, editor, manageRoster); !errors.Is(err, iam.ErrPermissionDenied) {
			t.Errorf("Editor can manage team %s: %v", target, err)
		}
	}
	if _, err := grant(owner, recipient, iam.RoleIDGrantAdmin, iam.ScopeTeam, &billing); err != nil {
		t.Errorf("Owner cannot appoint a team grant administrator: %v", err)
	}
	if _, err := grant(owner, recipient, iam.RoleIDGrantAdmin, iam.ScopeTenant, nil); !errors.Is(err, iam.ErrGrantManagementDenied) {
		t.Errorf("Owner appointed a tenant grant administrator: %v", err)
	}
	if _, err := grant(owner, recipient, iam.RoleIDTenantAdmin, iam.ScopeTenant, nil); !errors.Is(err, iam.ErrGrantManagementDenied) {
		t.Errorf("Owner appointed a Tenant administrator: %v", err)
	}
	if _, err := iam.RevokeBinding(ctx, admin, iam.RevokeBindingInput{BindingID: editorBinding.ID, Reason: "test complete"}); err != nil {
		t.Fatal(err)
	}
	read, err := iam.ExistingResourceCheck(secret.PermissionReadValues, billing, "dev", secret.TargetKindSecret, "example", nil, "1")
	if err != nil {
		t.Fatal(err)
	}
	if err := iam.AuthorizePrincipal(ctx, editor, read); !errors.Is(err, iam.ErrPermissionDenied) {
		t.Errorf("Editor retained inherited access after revocation: %v", err)
	}
}

func TestGrantAdministrationScope(t *testing.T) {
	ctx, pool := startIAMTestDatabase(t)
	payments, billing := slug.Slug("payments"), slug.Slug("billing")
	newUser := func(team slug.Slug, email string) iam.Principal {
		return iam.UserPrincipal(seedTeamAndUser(t, ctx, pool, team, email), email)
	}
	tenantAdmin := newUser("", "tenant-admin@example.com")
	tenantManager := newUser("", "tenant-manager@example.com")
	teamOwner := newUser(payments, "team-owner@example.com")
	teamManager := newUser(payments, "team-manager@example.com")
	recipient := newUser(billing, "recipient@example.com")

	if _, err := iam.BootstrapTenantAdmin(ctx, tenantAdmin.UserID, "initial setup"); err != nil {
		t.Fatal(err)
	}
	if _, err := iam.GrantBinding(ctx, tenantAdmin, iam.GrantBindingInput{
		Principal: tenantAdmin, RoleID: iam.RoleIDTeamOwner, ScopeType: iam.ScopeTeam, TeamSlug: &payments,
	}); !errors.Is(err, iam.ErrGrantManagementDenied) {
		t.Errorf("tenant administrator appointing themselves as Team owner: got %v, want ErrGrantManagementDenied", err)
	}
	ownerBinding, err := iam.GrantBinding(ctx, tenantAdmin, iam.GrantBindingInput{
		Principal: teamOwner, RoleID: iam.RoleIDTeamOwner, ScopeType: iam.ScopeTeam, TeamSlug: &payments,
		SyncExternal: true,
	})
	if err != nil {
		t.Fatalf("tenant administrator appointing another user as Team owner: %v", err)
	}
	if _, err := iam.GrantBinding(ctx, tenantAdmin, iam.GrantBindingInput{
		Principal: tenantManager, RoleID: iam.RoleIDGrantAdmin, ScopeType: iam.ScopeTenant,
	}); err != nil {
		t.Fatalf("appoint tenant Grant administrator: %v", err)
	}

	managerGrant := iam.GrantBindingInput{
		Principal: teamManager, RoleID: iam.RoleIDGrantAdmin, ScopeType: iam.ScopeTeam, TeamSlug: &payments,
	}
	if _, err := iam.GrantBinding(ctx, tenantAdmin, managerGrant); !errors.Is(err, iam.ErrGrantManagementDenied) {
		t.Errorf("appointing team Grant administrator without a direct team root: got %v, want ErrGrantManagementDenied", err)
	}
	invalidManager := managerGrant
	invalidManager.ConditionCEL = new(`resource.environment == "dev"`)
	if _, err := iam.GrantBinding(ctx, teamOwner, invalidManager); !errors.Is(err, iam.ErrInvalidTarget) {
		t.Errorf("conditional administrator binding: got %v, want ErrInvalidTarget", err)
	}
	invalidManager = managerGrant
	invalidManager.SyncExternal = true
	if _, err := iam.GrantBinding(ctx, teamOwner, invalidManager); !errors.Is(err, iam.ErrInvalidTarget) {
		t.Errorf("external sync for Grant administrator: got %v, want ErrInvalidTarget", err)
	}
	if _, err := iam.GrantBinding(ctx, teamOwner, managerGrant); err != nil {
		t.Fatalf("appoint team Grant administrator: %v", err)
	}

	appUpdate, err := iam.UpdateResourceCheck(application.PermissionUpdate, payments, "dev", application.TargetKindApplication, "checkout", nil, nil, "1")
	if err != nil {
		t.Fatal(err)
	}
	if err := iam.AuthorizePrincipal(ctx, teamManager, appUpdate); !errors.Is(err, iam.ErrPermissionDenied) {
		t.Errorf("Grant administrator without a resource binding: got %v, want ErrPermissionDenied", err)
	}

	sensitiveRole, err := iam.CreateRole(ctx, teamOwner, iam.CreateRoleInput{
		OwnerScope: iam.RoleOwnerTeam, OwnerTeamSlug: &payments, Name: "Secret reader",
		Permissions: []iam.Permission{secret.PermissionReadValues},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, permission := range []iam.Permission{iam.PermissionIAMBindingsManage, iam.PermissionIAMGrantAdminsManage} {
		if _, err := iam.CreateRole(ctx, teamOwner, iam.CreateRoleInput{
			OwnerScope: iam.RoleOwnerTeam, OwnerTeamSlug: &payments, Name: "Custom administrator",
			Permissions: []iam.Permission{permission},
		}); !errors.Is(err, iam.ErrInvalidTarget) {
			t.Errorf("putting %s in a custom role: got %v, want ErrInvalidTarget", permission, err)
		}
	}

	for _, tt := range []struct {
		name  string
		actor iam.Principal
		grant iam.GrantBindingInput
		want  error
	}{
		{"tenant Grant administrator grants ordinary tenant access", tenantManager, iam.GrantBindingInput{
			RoleID: iam.RoleIDJobWriter, ScopeType: iam.ScopeTenant,
		}, nil},
		{"tenant Grant administrator grants ordinary team access", tenantManager, iam.GrantBindingInput{
			RoleID: iam.RoleIDApplicationWriter, ScopeType: iam.ScopeTeam, TeamSlug: &billing,
		}, nil},
		{"tenant Grant administrator cannot grant team-only access", tenantManager, iam.GrantBindingInput{
			RoleID: sensitiveRole.ID, ScopeType: iam.ScopeTeam, TeamSlug: &payments,
		}, iam.ErrGrantManagementDenied},
		{"team admin grants team-only access", teamManager, iam.GrantBindingInput{
			RoleID: sensitiveRole.ID, ScopeType: iam.ScopeTeam, TeamSlug: &payments,
		}, nil},
		{"team admin cannot grant tenant access", teamManager, iam.GrantBindingInput{
			RoleID: iam.RoleIDApplicationWriter, ScopeType: iam.ScopeTenant,
		}, iam.ErrGrantManagementDenied},
		{"team admin cannot grant access to another team", teamManager, iam.GrantBindingInput{
			RoleID: iam.RoleIDApplicationWriter, ScopeType: iam.ScopeTeam, TeamSlug: &billing,
		}, iam.ErrGrantManagementDenied},
		{"team admin cannot appoint another grant admin", teamManager, iam.GrantBindingInput{
			RoleID: iam.RoleIDGrantAdmin, ScopeType: iam.ScopeTeam, TeamSlug: &payments,
		}, iam.ErrGrantManagementDenied},
		{"tenant Grant administrator cannot appoint a team owner", tenantManager, iam.GrantBindingInput{
			RoleID: iam.RoleIDTeamOwner, ScopeType: iam.ScopeTeam, TeamSlug: &payments,
		}, iam.ErrGrantManagementDenied},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.grant.Principal = recipient
			if _, err := iam.GrantBinding(ctx, tt.actor, tt.grant); !errors.Is(err, tt.want) {
				t.Errorf("GrantBinding: got %v, want %v", err, tt.want)
			}
		})
	}

	if _, err := iam.RevokeBinding(ctx, teamManager, iam.RevokeBindingInput{BindingID: ownerBinding.ID}); !errors.Is(err, iam.ErrGrantManagementDenied) {
		t.Errorf("team Grant administrator revoking the Team owner: got %v, want ErrGrantManagementDenied", err)
	}
}

func TestRoleInheritanceAndGrantDurability(t *testing.T) {
	baseCtx, pool := startIAMTestDatabase(t)
	payments := slug.Slug("payments")
	newUser := func(email string) iam.Principal {
		return iam.UserPrincipal(seedTeamAndUser(t, baseCtx, pool, payments, email), email)
	}
	tenantAdmin := newUser("tenant-admin@example.com")
	owner := newUser("owner@example.com")
	manager := newUser("manager@example.com")
	writer := newUser("writer@example.com")

	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	deadline := now.Add(time.Hour)
	later := deadline.Add(time.Second)
	ctx := iam.NewContext(baseCtx, pool, iam.WithClock(func() time.Time { return now }))
	if _, err := iam.BootstrapTenantAdmin(ctx, tenantAdmin.UserID, "initial setup"); err != nil {
		t.Fatal(err)
	}
	if _, err := iam.GrantBinding(ctx, tenantAdmin, iam.GrantBindingInput{
		Principal: owner, RoleID: iam.RoleIDTeamOwner, ScopeType: iam.ScopeTeam, TeamSlug: &payments, SyncExternal: true,
	}); err != nil {
		t.Fatal(err)
	}
	managerBinding, err := iam.GrantBinding(ctx, owner, iam.GrantBindingInput{
		Principal: manager, RoleID: iam.RoleIDGrantAdmin, ScopeType: iam.ScopeTeam, TeamSlug: &payments, ExpiresAt: &deadline,
	})
	if err != nil {
		t.Fatal(err)
	}
	role, err := iam.CreateRole(ctx, owner, iam.CreateRoleInput{
		OwnerScope: iam.RoleOwnerTeam, OwnerTeamSlug: &payments, Name: "Writer",
		Permissions: []iam.Permission{application.PermissionDelete},
	})
	if err != nil {
		t.Fatal(err)
	}
	dev := `resource.environment == "dev"`
	grant := iam.GrantBindingInput{
		Principal: writer, RoleID: role.ID, ScopeType: iam.ScopeTeam, TeamSlug: &payments, ConditionCEL: &dev,
	}
	if _, err := iam.GrantBinding(ctx, manager, grant); !errors.Is(err, iam.ErrGrantManagementDenied) {
		t.Errorf("permanent grant from expiring administrator: got %v, want ErrGrantManagementDenied", err)
	}
	grant.ExpiresAt = &deadline
	writerBinding, err := iam.GrantBinding(ctx, manager, grant)
	if err != nil {
		t.Fatalf("grant a dev-only writer binding until the administrator's expiry: %v", err)
	}

	updatedPermissions := []iam.Permission{secret.PermissionDelete}
	editorRole, err := iam.CreateRole(ctx, owner, iam.CreateRoleInput{
		OwnerScope: iam.RoleOwnerTeam, OwnerTeamSlug: &payments, Name: "Role editor",
		Permissions: []iam.Permission{iam.PermissionIAMRolesUpdate, iam.PermissionIAMBindingsRead},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := iam.GrantBinding(ctx, owner, iam.GrantBindingInput{
		Principal: manager, ScopeType: iam.ScopeTeam, TeamSlug: &payments, RoleID: editorRole.ID,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := iam.UpdateRole(ctx, manager, iam.UpdateRoleInput{RoleID: role.ID, Permissions: &updatedPermissions}); !errors.Is(err, iam.ErrGrantManagementDenied) {
		t.Errorf("expiring grant authority expanded a role used by existing grants: %v", err)
	}
	secretDelete, err := iam.ExistingResourceCheck(secret.PermissionDelete, payments, "dev", secret.TargetKindSecret, "example", nil, "1")
	if err != nil {
		t.Fatal(err)
	}
	if err := iam.AuthorizePrincipal(ctx, writer, secretDelete); !errors.Is(err, iam.ErrPermissionDenied) {
		t.Errorf("a denied role update changed the existing grant: %v", err)
	}
	if _, err := iam.UpdateRole(ctx, owner, iam.UpdateRoleInput{RoleID: role.ID, Permissions: &updatedPermissions}); err != nil {
		t.Fatal(err)
	}
	if err := iam.AuthorizePrincipal(ctx, writer, secretDelete); err != nil {
		t.Errorf("permission added to the role must take effect on the existing grant: %v", err)
	}
	prodDelete, err := iam.ExistingResourceCheck(secret.PermissionDelete, payments, "prod", secret.TargetKindSecret, "example", nil, "1")
	if err != nil {
		t.Fatal(err)
	}
	devDelete, err := iam.ExistingResourceCheck(application.PermissionDelete, payments, "dev", application.TargetKindApplication, "example", nil, "1")
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []iam.CheckRequest{prodDelete, devDelete} {
		if err := iam.AuthorizePrincipal(ctx, writer, check); !errors.Is(err, iam.ErrPermissionDenied) {
			t.Errorf("role change bypassed the grant condition or retained a removed permission: %v", err)
		}
	}
	expiredCtx := iam.NewContext(baseCtx, pool, iam.WithClock(func() time.Time { return deadline }))
	if err := iam.AuthorizePrincipal(expiredCtx, writer, secretDelete); !errors.Is(err, iam.ErrPermissionDenied) {
		t.Errorf("new permission bypassed the grant expiry: %v", err)
	}
	writerScope := iam.RecipientGrantScope{Principal: writer, Scope: iam.ScopeTeam, Team: &payments}
	current, err := iam.ListRecipientGrants(ctx, owner, writerScope)
	if err != nil {
		t.Fatal(err)
	}
	update := []iam.DesiredGrant{{BindingID: &writerBinding.ID, RoleID: role.ID, Condition: &dev, ExpiresAt: &later}}
	if _, err := iam.SetRecipientGrants(ctx, manager, writerScope, current.Revision, "", update); !errors.Is(err, iam.ErrGrantManagementDenied) {
		t.Errorf("update beyond the administrator's deadline: got %v, want ErrGrantManagementDenied", err)
	}
	update[0].ExpiresAt = new(deadline.Add(-time.Minute))
	saved, err := iam.SetRecipientGrants(ctx, manager, writerScope, current.Revision, "", update)
	if err != nil {
		t.Fatalf("update dev-only writer binding: %v", err)
	}

	grant.ExpiresAt = &later
	if _, err := iam.GrantBinding(expiredCtx, manager, grant); !errors.Is(err, iam.ErrGrantManagementDenied) {
		t.Errorf("issuing a grant exactly at administrator expiry: got %v, want ErrGrantManagementDenied", err)
	}
	if _, err := iam.RevokeBinding(ctx, owner, iam.RevokeBindingInput{BindingID: managerBinding.ID, Reason: "manager rotated off the project"}); err != nil {
		t.Fatal(err)
	}
	update[0].ExpiresAt = &deadline
	if _, err := iam.SetRecipientGrants(ctx, manager, writerScope, saved.Revision, "", update); !errors.Is(err, iam.ErrGrantManagementDenied) {
		t.Errorf("update by a revoked administrator: got %v, want ErrGrantManagementDenied", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, manager.UserID); err != nil {
		t.Fatal(err)
	}
	if err := iam.AuthorizePrincipal(ctx, writer, secretDelete); err != nil {
		t.Errorf("grant must survive the removal of its issuer: %v", err)
	}

	roster, err := iam.ListTeamRoster(ctx, payments)
	if err != nil {
		t.Fatal(err)
	}
	gotSync := make(map[string]bool)
	for _, member := range roster {
		gotSync[member.Email] = member.SyncExternal
	}
	if diff := cmp.Diff(map[string]bool{owner.Identity: true, writer.Identity: false}, gotSync); diff != "" {
		t.Errorf("active roster external sync (-want +got):\n%s", diff)
	}

	if _, err := iam.RevokeBinding(ctx, owner, iam.RevokeBindingInput{BindingID: writerBinding.ID, Reason: "access no longer needed"}); err != nil {
		t.Fatal(err)
	}
	if err := iam.AuthorizePrincipal(ctx, writer, secretDelete); !errors.Is(err, iam.ErrPermissionDenied) {
		t.Errorf("authorize after revocation: got %v, want ErrPermissionDenied", err)
	}
	for _, includeHistorical := range []bool{false, true} {
		bindings, err := iam.ListBindings(ctx, owner, iam.ScopeTeam, &payments, includeHistorical)
		if err != nil {
			t.Fatal(err)
		}
		hasWriterBinding := slices.ContainsFunc(bindings, func(b *iam.Binding) bool { return b.ID == writerBinding.ID })
		if hasWriterBinding != includeHistorical {
			t.Errorf("listing with includeHistorical=%v returned revoked writer binding: %v", includeHistorical, hasWriterBinding)
		}
	}
	var auditCount int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM iam_audit_entries
		WHERE target_binding_id = $1 AND action IN ('BINDING_GRANTED', 'BINDING_UPDATED', 'BINDING_REVOKED')
	`, writerBinding.ID).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 3 {
		t.Errorf("writer binding audit entries: got %d, want 3", auditCount)
	}
}
