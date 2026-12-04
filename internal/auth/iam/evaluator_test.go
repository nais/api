package iam_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nais/api/internal/auth/iam"
	_ "github.com/nais/api/internal/auth/iamcatalog"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/workload/application"
	"github.com/nais/api/internal/workload/secret"
)

func TestCELValidationAndBounds(t *testing.T) {
	valid := []string{
		`resource.environment == "dev"`,
		`resource.environment == "dev" && "priority" in resource.labels && resource.labels["priority"] == "high"`,
		`resource.team == "payments" && resource.kind == "Application" && resource.name.startsWith("pay-")`,
	}
	for _, expr := range valid {
		if err := iam.ValidateCondition(expr); err != nil {
			t.Errorf("ValidateCondition(%q) unexpected error: %v", expr, err)
		}
	}

	invalid := []struct {
		name string
		expr string
	}{
		{name: "empty", expr: "   "},
		{name: "non-boolean return", expr: `resource.environment`},
		{name: "unknown resource field", expr: `resource.namespace == "payments"`},
		{name: "wrong type comparison", expr: `resource.environment == 42`},
		{name: "oversized source", expr: strings.Repeat("true && ", 400) + "true"},
		{name: "excessive AST nodes", expr: strings.Repeat(`resource.name != "x" && `, 50) + `true`},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			err := iam.ValidateCondition(tt.expr)
			if !errors.Is(err, iam.ErrInvalidCondition) {
				t.Errorf("ValidateCondition(%q) error = %v, want ErrInvalidCondition", tt.name, err)
			}
		})
	}
}

func TestExplicitDirectTeamCheckRequiresMatchingTeamGrant(t *testing.T) {
	payments := slug.Slug("payments")
	admin := iam.UserPrincipal(uuid.New(), "admin@example.com")
	tenantGrant := &iam.Binding{
		ID:                 uuid.New(),
		RoleID:             iam.RoleIDTenantAdmin,
		ScopeType:          iam.ScopeTenant,
		GrantedPermissions: []iam.Permission{application.PermissionUpdate},
	}
	devGrant := &iam.Binding{
		ID:                 uuid.New(),
		RoleID:             iam.RoleIDApplicationWriter,
		ScopeType:          iam.ScopeTeam,
		ScopeTeamSlug:      &payments,
		ConditionCEL:       new(`resource.environment == "dev"`),
		GrantedPermissions: []iam.Permission{application.PermissionUpdate},
	}

	for _, tt := range []struct {
		name        string
		environment string
		directOnly  bool
		bindings    []*iam.Binding
		wantAllowed bool
	}{
		{"ordinary check with tenant grant", "dev", false, []*iam.Binding{tenantGrant}, true},
		{"direct check with tenant grant only", "dev", true, []*iam.Binding{tenantGrant}, false},
		{"direct check with matching team grant", "dev", true, []*iam.Binding{tenantGrant, devGrant}, true},
		{"direct check outside team grant condition", "prod", true, []*iam.Binding{tenantGrant, devGrant}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req, err := iam.UpdateResourceCheck(application.PermissionUpdate, payments, tt.environment, application.TargetKindApplication, "checkout", nil, nil, "1")
			if err != nil {
				t.Fatal(err)
			}
			req.TeamBindingOnly = tt.directOnly
			decisions, err := iam.EvaluateSnapshot(t.Context(), admin, []iam.CheckRequest{req}, iam.PolicySnapshot{
				Now: time.Now(), Bindings: tt.bindings,
			})
			if err != nil {
				t.Fatal(err)
			}
			if decisions[0].Allowed != tt.wantAllowed {
				t.Errorf("allowed = %t, want %t", decisions[0].Allowed, tt.wantAllowed)
			}
		})
	}
}

func TestEvaluatorTwoStateLabelsAdditiveGrantsAndClockBoundary(t *testing.T) {
	ctx := context.Background()
	payments := slug.Slug("payments")
	alice := iam.UserPrincipal(uuid.New(), "alice@example.com")

	deadlineUTC := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	deadlineOslo := deadlineUTC.In(time.FixedZone("CET", 3600))
	cond := `resource.environment == "dev" && "priority" in resource.labels && resource.labels["priority"] == "high"`

	devHighBindingID := uuid.New()
	devHighBinding := &iam.Binding{
		ID:                 devHighBindingID,
		PrincipalKind:      iam.PrincipalUser,
		UserID:             &alice.UserID,
		RoleID:             iam.RoleIDApplicationWriter,
		ScopeType:          iam.ScopeTeam,
		ScopeTeamSlug:      &payments,
		ConditionCEL:       &cond,
		ExpiresAt:          &deadlineOslo,
		GrantedPermissions: []iam.Permission{application.PermissionUpdate, application.PermissionCreate},
	}

	snapBeforeExpiry := iam.PolicySnapshot{
		Now:      deadlineUTC.Add(-time.Nanosecond),
		Bindings: []*iam.Binding{devHighBinding},
	}

	// 1. Authorized update where both Before and After satisfy priority=high in dev.
	validLabels := []*model.ResourceLabel{{Key: "priority", Value: "high"}}
	okUpdate, err := iam.UpdateResourceCheck(
		application.PermissionUpdate,
		payments, "dev", application.TargetKindApplication, "checkout",
		map[string]string{"priority": "high"}, &validLabels, "10",
	)
	if err != nil {
		t.Fatal(err)
	}
	decs, err := iam.EvaluateSnapshot(ctx, alice, []iam.CheckRequest{okUpdate}, snapBeforeExpiry)
	if err != nil {
		t.Fatalf("EvaluateSnapshot: %v", err)
	}
	if !decs[0].Allowed {
		t.Errorf("expected allow at T - 1ns, got %+v", decs[0])
	}

	// 2. Reject turning a nonmatching object (priority=low) into a matching one (priority=high).
	escalateIntoScope, err := iam.UpdateResourceCheck(
		application.PermissionUpdate,
		payments, "dev", application.TargetKindApplication, "checkout",
		map[string]string{"priority": "low"}, &validLabels, "10",
	)
	if err != nil {
		t.Fatal(err)
	}
	decs, err = iam.EvaluateSnapshot(ctx, alice, []iam.CheckRequest{escalateIntoScope}, snapBeforeExpiry)
	if err != nil {
		t.Fatal(err)
	}
	if decs[0].Allowed {
		t.Error("expected deny when existing object does not match label condition")
	}

	// 3. Reject relabeling a matching object (priority=high) out of scope (priority=low).
	lowLabels := []*model.ResourceLabel{{Key: "priority", Value: "low"}}
	moveOutOfScope, err := iam.UpdateResourceCheck(
		application.PermissionUpdate,
		payments, "dev", application.TargetKindApplication, "checkout",
		map[string]string{"priority": "high"}, &lowLabels, "10",
	)
	if err != nil {
		t.Fatal(err)
	}
	decs, err = iam.EvaluateSnapshot(ctx, alice, []iam.CheckRequest{moveOutOfScope}, snapBeforeExpiry)
	if err != nil {
		t.Fatal(err)
	}
	if decs[0].Allowed {
		t.Error("expected deny when resulting object moves outside label condition")
	}

	// 4. Reject prod environment or Secret target kind.
	prodUpdate, err := iam.UpdateResourceCheck(
		application.PermissionUpdate,
		payments, "prod", application.TargetKindApplication, "checkout",
		map[string]string{"priority": "high"}, &validLabels, "10",
	)
	if err != nil {
		t.Fatal(err)
	}
	secretCreate, err := iam.CreateResourceCheck(
		secret.PermissionCreate,
		payments, "dev", secret.TargetKindSecret, "my-secret", validLabels,
	)
	if err != nil {
		t.Fatal(err)
	}
	decs, err = iam.EvaluateSnapshot(ctx, alice, []iam.CheckRequest{prodUpdate, secretCreate}, snapBeforeExpiry)
	if err != nil {
		t.Fatal(err)
	}
	if decs[0].Allowed || decs[1].Allowed {
		t.Errorf("expected deny for prod and secret, got %+v", decs)
	}

	// 5. Exclusive clock boundary: deny at exact instant T and T + 1ns (including across timezone offsets).
	for _, instant := range []time.Time{
		deadlineUTC,
		deadlineOslo,
		deadlineUTC.In(time.FixedZone("EST", -5*3600)),
		deadlineUTC.Add(time.Nanosecond),
	} {
		decs, err := iam.EvaluateSnapshot(ctx, alice, []iam.CheckRequest{okUpdate}, iam.PolicySnapshot{
			Now:      instant,
			Bindings: []*iam.Binding{devHighBinding},
		})
		if err != nil {
			t.Fatal(err)
		}
		if decs[0].Allowed {
			t.Errorf("expected exclusive expiry deny at %s, got allow", instant.Format(time.RFC3339Nano))
		}
	}

	// 6. Additive unconditional tenant grant is NOT reduced by conditional/expired team binding.
	tenantBinding := &iam.Binding{
		ID:                 uuid.New(),
		PrincipalKind:      iam.PrincipalUser,
		UserID:             &alice.UserID,
		RoleID:             iam.RoleIDApplicationWriter,
		ScopeType:          iam.ScopeTenant,
		GrantedPermissions: []iam.Permission{application.PermissionUpdate},
	}
	decs, err = iam.EvaluateSnapshot(ctx, alice, []iam.CheckRequest{prodUpdate, moveOutOfScope}, iam.PolicySnapshot{
		Now:      deadlineUTC.Add(time.Hour),
		Bindings: []*iam.Binding{devHighBinding, tenantBinding},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !decs[0].Allowed || !decs[1].Allowed {
		t.Errorf("expected unconditional tenant binding to allow prodUpdate and moveOutOfScope, got %+v", decs)
	}
}

func TestEvaluatorCurrentRolePermissionsAndErrorHandling(t *testing.T) {
	ctx := context.Background()
	payments := slug.Slug("payments")
	alice := iam.UserPrincipal(uuid.New(), "alice@example.com")
	customRoleID := uuid.New()

	customRole := &iam.RoleDefinition{
		ID:            customRoleID,
		OwnerScope:    iam.RoleOwnerTeam,
		OwnerTeamSlug: &payments,
		Name:          "Custom",
		Permissions:   []iam.Permission{application.PermissionDelete, secret.PermissionDelete},
	}
	binding := &iam.Binding{
		ID:                 uuid.New(),
		PrincipalKind:      iam.PrincipalUser,
		UserID:             &alice.UserID,
		RoleID:             customRoleID,
		ScopeType:          iam.ScopeTeam,
		ScopeTeamSlug:      &payments,
		GrantedPermissions: []iam.Permission{application.PermissionDelete},
	}

	appDel, _ := iam.ExistingResourceCheck(application.PermissionDelete, payments, "dev", application.TargetKindApplication, "app", nil, "1")
	secDel, _ := iam.ExistingResourceCheck(secret.PermissionDelete, payments, "dev", secret.TargetKindSecret, "sec", nil, "1")

	decs, err := iam.EvaluateSnapshot(ctx, alice, []iam.CheckRequest{appDel, secDel}, iam.PolicySnapshot{
		Now:      time.Now(),
		Bindings: []*iam.Binding{binding},
		Roles:    map[uuid.UUID]*iam.RoleDefinition{customRoleID: customRole},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !decs[0].Allowed {
		t.Error("expected applications.delete to be allowed")
	}
	if !decs[1].Allowed {
		t.Error("expected newly added secrets.delete to take effect on the existing grant")
	}

	customRole.Permissions = []iam.Permission{secret.PermissionDelete}
	decs, err = iam.EvaluateSnapshot(ctx, alice, []iam.CheckRequest{appDel}, iam.PolicySnapshot{
		Now:      time.Now(),
		Bindings: []*iam.Binding{binding},
		Roles:    map[uuid.UUID]*iam.RoleDefinition{customRoleID: customRole},
	})
	if err != nil {
		t.Fatal(err)
	}
	if decs[0].Allowed {
		t.Error("expected removing permission from role to revoke access immediately")
	}

	// Unresolved labels when condition inspects resource.labels (even negated!) must return DecisionUnresolved, NEVER allow.
	negatedLabelCond := `!("blocked" in resource.labels)`
	labelBinding := &iam.Binding{
		ID:                 uuid.New(),
		PrincipalKind:      iam.PrincipalUser,
		UserID:             &alice.UserID,
		RoleID:             iam.RoleIDApplicationWriter,
		ScopeType:          iam.ScopeTeam,
		ScopeTeamSlug:      &payments,
		ConditionCEL:       &negatedLabelCond,
		GrantedPermissions: []iam.Permission{application.PermissionCreate},
	}
	unresolvedCreate, _ := iam.UnresolvedLabelsCheck(application.PermissionCreate, payments, "dev", application.TargetKindApplication, "app")
	decs, err = iam.EvaluateSnapshot(ctx, alice, []iam.CheckRequest{unresolvedCreate}, iam.PolicySnapshot{
		Now:      time.Now(),
		Bindings: []*iam.Binding{labelBinding},
	})
	if err != nil {
		t.Fatal(err)
	}
	if decs[0].Allowed || decs[0].Status != iam.DecisionUnresolved {
		t.Errorf("expected DecisionUnresolved for negated label check with unresolved labels, got %+v", decs[0])
	}

	// Runtime CEL error (index into missing map key without `in` guard) surfaces ErrEvaluationFailed, never allow.
	missingKeyCond := `resource.labels["missing"] == "val"`
	errBinding := &iam.Binding{
		ID:                 uuid.New(),
		PrincipalKind:      iam.PrincipalUser,
		UserID:             &alice.UserID,
		RoleID:             iam.RoleIDApplicationWriter,
		ScopeType:          iam.ScopeTeam,
		ScopeTeamSlug:      &payments,
		ConditionCEL:       &missingKeyCond,
		GrantedPermissions: []iam.Permission{application.PermissionDelete},
	}
	_, err = iam.EvaluateSnapshot(ctx, alice, []iam.CheckRequest{appDel}, iam.PolicySnapshot{
		Now:      time.Now(),
		Bindings: []*iam.Binding{errBinding},
	})
	if !errors.Is(err, iam.ErrEvaluationFailed) {
		t.Errorf("expected ErrEvaluationFailed for CEL runtime error, got %v", err)
	}

	// Cancelled context returns ErrEvaluationFailed.
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = iam.EvaluateSnapshot(cancelledCtx, alice, []iam.CheckRequest{appDel}, iam.PolicySnapshot{Now: time.Now()})
	if !errors.Is(err, iam.ErrEvaluationFailed) {
		t.Errorf("expected ErrEvaluationFailed on cancelled context, got %v", err)
	}
}

func TestSnapshotMatchesGrantAudiences(t *testing.T) {
	payments := slug.Slug("payments")
	user := iam.UserPrincipal(uuid.New(), "user@example.com")
	req, err := iam.CreateResourceCheck(application.PermissionCreate, payments, "dev", application.TargetKindApplication, "example", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		principal  iam.Principal
		audience   iam.AccessGrantAudience
		membership iam.AccessGrantAudience
		want       bool
	}{
		{"signed-in user", user, iam.AudienceAllUsers, "", true},
		{"automation", iam.ServiceAccountPrincipal(uuid.New(), "automation"), iam.AudienceAllUsers, "", false},
		{"team member", user, iam.AudienceTeamMembers, iam.AudienceTeamMembers, true},
		{"owner is not a regular member", user, iam.AudienceTeamMembers, iam.AudienceTeamOwners, false},
		{"no matching membership", user, iam.AudienceTeamOwners, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decisions, err := iam.EvaluateSnapshot(t.Context(), tc.principal, []iam.CheckRequest{req}, iam.PolicySnapshot{
				Now: time.Now(), TeamMemberships: map[slug.Slug]iam.AccessGrantAudience{payments: tc.membership},
				Bindings: []*iam.Binding{{
					ID: uuid.New(), PrincipalKind: iam.PrincipalKind(tc.audience), RoleID: iam.RoleIDApplicationWriter,
					ScopeType: iam.ScopeTeam, ScopeTeamSlug: &payments,
				}},
			})
			if err != nil || len(decisions) != 1 || decisions[0].Allowed != tc.want {
				t.Errorf("wanted allowed=%v, got %v, error=%v", tc.want, decisions, err)
			}
		})
	}
}
