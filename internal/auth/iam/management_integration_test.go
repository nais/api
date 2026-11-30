//go:build integration_test

package iam_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/workload"
	"github.com/nais/api/internal/workload/application"
	"github.com/nais/api/internal/workload/job"
	"github.com/nais/api/internal/workload/secret"
)

func TestDelegationDurabilityRoleEditAndSuccessorRevocation(t *testing.T) {
	baseCtx, pool := startIAMTestDatabase(t)

	payments := slug.Slug("payments")
	tadminID := seedTeamAndUser(t, baseCtx, pool, payments, "tadmin@example.com")
	ownerOneID := seedTeamAndUser(t, baseCtx, pool, payments, "owner1@example.com")
	ownerTwoID := seedTeamAndUser(t, baseCtx, pool, payments, "owner2@example.com")
	devMgrID := seedTeamAndUser(t, baseCtx, pool, payments, "devmgr@example.com")
	devUserID := seedTeamAndUser(t, baseCtx, pool, payments, "devuser@example.com")

	tadmin := iam.UserPrincipal(tadminID, "tadmin@example.com")
	ownerOne := iam.UserPrincipal(ownerOneID, "owner1@example.com")
	ownerTwo := iam.UserPrincipal(ownerTwoID, "owner2@example.com")
	devMgr := iam.UserPrincipal(devMgrID, "devmgr@example.com")
	devUser := iam.UserPrincipal(devUserID, "devuser@example.com")

	wednesday := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	thursday := wednesday.Add(24 * time.Hour)
	friday := wednesday.Add(48 * time.Hour)
	saturday := wednesday.Add(72 * time.Hour)

	currentNow := wednesday
	ctx := iam.NewContext(baseCtx, pool, iam.WithClock(func() time.Time { return currentNow }))

	if _, err := iam.BootstrapTenantAdmin(ctx, tadminID, "bootstrap"); err != nil {
		t.Fatalf("BootstrapTenantAdmin: %v", err)
	}

	// Tenant admin CANNOT self-grant Team owner (which includes team-strict sensitive permissions like secrets.read_values).
	if _, err := iam.GrantBinding(ctx, tadmin, iam.GrantBindingInput{
		Principal: tadmin,
		RoleID:    iam.RoleIDTeamOwner,
		ScopeType: iam.ScopeTeam,
		TeamSlug:  &payments,
	}); !errors.Is(err, iam.ErrDelegationDenied) {
		t.Errorf("expected ErrDelegationDenied when tenant admin attempts to self-grant Team owner, got %v", err)
	}

	// Tenant admin grants Team owner to ownerOne and ownerTwo on payments (unscoped, syncExternal=true).
	if _, err := iam.GrantBinding(ctx, tadmin, iam.GrantBindingInput{
		Principal:    ownerOne,
		RoleID:       iam.RoleIDTeamOwner,
		ScopeType:    iam.ScopeTeam,
		TeamSlug:     &payments,
		SyncExternal: true,
	}); err != nil {
		t.Fatalf("grant ownerOne: %v", err)
	}
	ownerTwoBinding, err := iam.GrantBinding(ctx, tadmin, iam.GrantBindingInput{
		Principal:    ownerTwo,
		RoleID:       iam.RoleIDTeamOwner,
		ScopeType:    iam.ScopeTeam,
		TeamSlug:     &payments,
		SyncExternal: true,
	})
	if err != nil {
		t.Fatalf("grant ownerTwo: %v", err)
	}

	// ownerOne creates a team custom role "App Delegator" allowing devMgr to manage bindings & roles
	// and delegate Application writer permissions.
	delegatorRole, err := iam.CreateRole(ctx, ownerOne, iam.CreateRoleInput{
		OwnerScope:    iam.RoleOwnerTeam,
		OwnerTeamSlug: &payments,
		Name:          "App Delegator",
		Description:   "Delegates application permissions",
		Permissions: []iam.RolePermissionEntry{
			{Permission: iam.PermissionIAMBindingsManage},
			{Permission: iam.PermissionIAMBindingsRead},
			{Permission: iam.PermissionIAMRolesUpdate},
			{Permission: application.PermissionCreate, CanDelegate: true},
			{Permission: application.PermissionUpdate, CanDelegate: true},
			{Permission: application.PermissionDelete, CanDelegate: true},
			{Permission: application.PermissionRestart, CanDelegate: true},
			{Permission: workload.PermissionImageCreate, CanDelegate: true},
			{Permission: workload.PermissionImageUpdate, CanDelegate: true},
			{Permission: job.PermissionUpdate},
		},
	})
	if err != nil {
		t.Fatalf("CreateRole(App Delegator): %v", err)
	}

	// ownerOne grants App Delegator to devMgr restricted to dev, expiring Friday!
	devCond := `resource.environment == "dev"`
	devMgrBinding, err := iam.GrantBinding(ctx, ownerOne, iam.GrantBindingInput{
		Principal:    devMgr,
		RoleID:       delegatorRole.ID,
		ScopeType:    iam.ScopeTeam,
		TeamSlug:     &payments,
		ConditionCEL: &devCond,
		ExpiresAt:    &friday,
	})
	if err != nil {
		t.Fatalf("grant devMgr: %v", err)
	}

	// 1. devMgr CANNOT grant Secret writer (lacks delegation authority for secrets).
	if _, err := iam.GrantBinding(ctx, devMgr, iam.GrantBindingInput{
		Principal:    devUser,
		RoleID:       iam.RoleIDSecretWriter,
		ScopeType:    iam.ScopeTeam,
		TeamSlug:     &payments,
		ConditionCEL: &devCond,
		ExpiresAt:    &friday,
	}); !errors.Is(err, iam.ErrDelegationDenied) {
		t.Errorf("expected ErrDelegationDenied for Secret writer, got %v", err)
	}

	// 2. devMgr CANNOT grant Application writer without an expiry, or expiring Saturday (after Friday).
	if _, err := iam.GrantBinding(ctx, devMgr, iam.GrantBindingInput{
		Principal:    devUser,
		RoleID:       iam.RoleIDApplicationWriter,
		ScopeType:    iam.ScopeTeam,
		TeamSlug:     &payments,
		ConditionCEL: &devCond,
		ExpiresAt:    nil,
	}); !errors.Is(err, iam.ErrDelegationDenied) {
		t.Errorf("expected ErrDelegationDenied for permanent grant from expiring delegator, got %v", err)
	}
	if _, err := iam.GrantBinding(ctx, devMgr, iam.GrantBindingInput{
		Principal:    devUser,
		RoleID:       iam.RoleIDApplicationWriter,
		ScopeType:    iam.ScopeTeam,
		TeamSlug:     &payments,
		ConditionCEL: &devCond,
		ExpiresAt:    &saturday,
	}); !errors.Is(err, iam.ErrDelegationDenied) {
		t.Errorf("expected ErrDelegationDenied for Saturday grant from Friday delegator, got %v", err)
	}

	// 3. devMgr CANNOT grant unconditional Application writer or prod Application writer.
	if _, err := iam.GrantBinding(ctx, devMgr, iam.GrantBindingInput{
		Principal:    devUser,
		RoleID:       iam.RoleIDApplicationWriter,
		ScopeType:    iam.ScopeTeam,
		TeamSlug:     &payments,
		ConditionCEL: nil,
		ExpiresAt:    &friday,
	}); !errors.Is(err, iam.ErrDelegationDenied) {
		t.Errorf("expected ErrDelegationDenied for unconditional grant from dev delegator, got %v", err)
	}
	prodCond := `resource.environment == "prod"`
	if _, err := iam.GrantBinding(ctx, devMgr, iam.GrantBindingInput{
		Principal:    devUser,
		RoleID:       iam.RoleIDApplicationWriter,
		ScopeType:    iam.ScopeTeam,
		TeamSlug:     &payments,
		ConditionCEL: &prodCond,
		ExpiresAt:    &friday,
	}); !errors.Is(err, iam.ErrDelegationDenied) {
		t.Errorf("expected ErrDelegationDenied for prod grant from dev delegator, got %v", err)
	}

	// 4. devMgr CAN grant Application writer in dev expiring Friday!
	devUserBinding, err := iam.GrantBinding(ctx, devMgr, iam.GrantBindingInput{
		Principal:    devUser,
		RoleID:       iam.RoleIDApplicationWriter,
		ScopeType:    iam.ScopeTeam,
		TeamSlug:     &payments,
		ConditionCEL: &devCond,
		ExpiresAt:    &friday,
	})
	if err != nil {
		t.Fatalf("valid dev grant failed: %v", err)
	}

	// devMgr (conditional dev manager) CANNOT revoke unconditional Team owner binding!
	if _, err := iam.RevokeBinding(ctx, devMgr, iam.RevokeBindingInput{
		BindingID: ownerTwoBinding.ID,
		Reason:    "attempted privilege disruption",
	}); !errors.Is(err, iam.ErrPermissionDenied) {
		t.Errorf("expected conditional devMgr to be denied revoking unconditional Team owner binding, got %v", err)
	}

	// 5. Self-escalation via custom role edit: devMgr has iam.roles.update in dev, so editing App Delegator
	// in dev succeeds only if target matches dev (note TeamTargetCheck has env=""), AND even if ownerOne edits
	// App Delegator to add secrets.delete, devMgr's existing binding does NOT gain secrets.delete!
	widenedPerms := append(slices.Clone(delegatorRole.Permissions), iam.RolePermissionEntry{
		Permission:  secret.PermissionDelete,
		CanDelegate: true,
	})
	for i := range widenedPerms {
		if widenedPerms[i].Permission == job.PermissionUpdate {
			widenedPerms[i].CanDelegate = true
		}
	}
	if _, err := iam.UpdateRole(ctx, ownerOne, iam.UpdateRoleInput{
		RoleID:      delegatorRole.ID,
		Permissions: &widenedPerms,
	}); err != nil {
		t.Fatalf("UpdateRole by ownerOne: %v", err)
	}
	secDelCheck, _ := iam.ExistingResourceCheck(secret.PermissionDelete, payments, "dev", secret.TargetKindSecret, "s", nil, "1")
	if err := iam.AuthorizePrincipal(ctx, devMgr, secDelCheck); !errors.Is(err, iam.ErrPermissionDenied) {
		t.Errorf("expected devMgr NOT to gain secrets.delete after role edit without binding re-authorization, got %v", err)
	}
	jobEditor, err := iam.CreateRole(ctx, ownerOne, iam.CreateRoleInput{
		OwnerScope:    iam.RoleOwnerTeam,
		OwnerTeamSlug: &payments,
		Name:          "Job editor",
		Permissions:   []iam.RolePermissionEntry{{Permission: job.PermissionUpdate}},
	})
	if err != nil {
		t.Fatal(err)
	}
	jobUpdate, err := iam.UpdateResourceCheck(job.PermissionUpdate, payments, "dev", job.TargetKindJob, "scheduled-job", nil, nil, "1")
	if err != nil {
		t.Fatal(err)
	}
	if err := iam.AuthorizePrincipal(ctx, devMgr, jobUpdate); err != nil {
		t.Errorf("existing use-only Job update should still be allowed: %v", err)
	}
	if _, err := iam.GrantBinding(ctx, devMgr, iam.GrantBindingInput{
		Principal:    devUser,
		RoleID:       jobEditor.ID,
		ScopeType:    iam.ScopeTeam,
		TeamSlug:     &payments,
		ConditionCEL: &devCond,
		ExpiresAt:    &friday,
	}); !errors.Is(err, iam.ErrDelegationDenied) {
		t.Errorf("editing a role must not let existing use-only holders delegate Job updates: %v", err)
	}

	// 6. Durability: on Thursday, ownerOne revokes devMgr's binding AND ownerOne is deleted!
	// devUser's Friday binding MUST remain active on Thursday!
	currentNow = thursday
	if _, err := iam.RevokeBinding(ctx, ownerOne, iam.RevokeBindingInput{
		BindingID: devMgrBinding.ID,
		Reason:    "devMgr rotated off project",
	}); err != nil {
		t.Fatalf("RevokeBinding(devMgr): %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, ownerOneID); err != nil {
		t.Fatalf("delete ownerOne: %v", err)
	}

	var emptyLabels []*model.ResourceLabel
	devAppUpdate, _ := iam.UpdateResourceCheck(application.PermissionUpdate, payments, "dev", application.TargetKindApplication, "checkout", nil, &emptyLabels, "1")
	if err := iam.AuthorizePrincipal(ctx, devUser, devAppUpdate); err != nil {
		t.Fatalf("expected durable devUser grant to remain valid on Thursday after issuer removal: %v", err)
	}

	// devMgr (whose authority was revoked) CANNOT renew devUser's binding.
	laterThursday := thursday.Add(2 * time.Hour)
	if _, err := iam.RenewBinding(ctx, devMgr, iam.RenewBindingInput{
		BindingID:    devUserBinding.ID,
		ConditionCEL: &devCond,
		ExpiresAt:    &laterThursday,
	}); err == nil {
		t.Error("expected revoked devMgr to fail renewing devUser binding")
	}

	// Roster check on Thursday: ownerTwo (SyncExternal=true) and devUser (SyncExternal=false) are direct members;
	// revoked devMgr is no longer in active roster, and remains visible in historical bindings!
	roster, err := iam.ListTeamRoster(ctx, payments)
	if err != nil {
		t.Fatalf("ListTeamRoster: %v", err)
	}
	if len(roster) != 2 {
		t.Fatalf("expected 2 active roster members (ownerTwo + devUser), got %+v", roster)
	}
	for _, m := range roster {
		if m.UserID == devUserID && m.SyncExternal {
			t.Error("scoped devUser binding must have SyncExternal=false")
		}
		if m.UserID == ownerTwoID && !m.SyncExternal {
			t.Error("unscoped ownerTwo binding must have SyncExternal=true")
		}
	}

	activeBindings, err := iam.ListBindings(ctx, ownerTwo, iam.ScopeTeam, &payments, false)
	if err != nil {
		t.Fatalf("ListBindings(active): %v", err)
	}
	historicalBindings, err := iam.ListBindings(ctx, ownerTwo, iam.ScopeTeam, &payments, true)
	if err != nil {
		t.Fatalf("ListBindings(historical): %v", err)
	}
	if len(historicalBindings) <= len(activeBindings) {
		t.Errorf("expected historical bindings (%d) > active bindings (%d)", len(historicalBindings), len(activeBindings))
	}

	// 7. Successor (ownerTwo) can inspect and revoke devUser's durable binding before Friday!
	if _, err := iam.RevokeBinding(ctx, ownerTwo, iam.RevokeBindingInput{
		BindingID: devUserBinding.ID,
		Reason:    "revoked by successor ownerTwo",
	}); err != nil {
		t.Fatalf("successor RevokeBinding: %v", err)
	}
	if err := iam.AuthorizePrincipal(ctx, devUser, devAppUpdate); !errors.Is(err, iam.ErrPermissionDenied) {
		t.Errorf("expected devUser access revoked immediately, got %v", err)
	}
}
