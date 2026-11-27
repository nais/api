//go:build integration_test

package iam_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/auth/iam/iamsql"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/workload/application"
	"github.com/nais/api/internal/workload/secret"
)

func TestDatabaseEvaluatorMembershipAndClockExpiry(t *testing.T) {
	baseCtx, pool := startIAMTestDatabase(t)
	q := iamsql.New(pool)

	payments := slug.Slug("payments")
	aliceID := seedTeamAndUser(t, baseCtx, pool, payments, "alice@example.com")
	tenantAdminID := seedTeamAndUser(t, baseCtx, pool, "", "tadmin@example.com")

	alice := iam.UserPrincipal(aliceID, "alice@example.com")
	tenantAdmin := iam.UserPrincipal(tenantAdminID, "tadmin@example.com")

	currentNow := time.Date(2026, 11, 27, 15, 0, 0, 0, time.UTC)
	ctx := iam.NewContext(baseCtx, pool, iam.WithClock(func() time.Time { return currentNow }))

	if _, err := iam.BootstrapTenantAdmin(ctx, tenantAdminID, "bootstrap test"); err != nil {
		t.Fatalf("BootstrapTenantAdmin: %v", err)
	}

	// Inherited tenant access alone is NOT direct team membership, and does NOT grant team-strict secrets.read_values.
	isMember, err := iam.IsDirectTeamMember(ctx, tenantAdmin, payments)
	if err != nil {
		t.Fatal(err)
	}
	if isMember {
		t.Error("tenant admin without direct team binding must not report direct team membership")
	}
	secretValuesReq, err := iam.ExistingResourceCheck(secret.PermissionReadValues, payments, "dev", secret.TargetKindSecret, "creds", nil, "1")
	if err != nil {
		t.Fatal(err)
	}
	if err := iam.AuthorizePrincipal(ctx, tenantAdmin, secretValuesReq); !errors.Is(err, iam.ErrPermissionDenied) {
		t.Errorf("expected tenant admin to be denied strict team-only secrets.read_values, got %v", err)
	}

	// Grant Alice Application writer on payments with condition resource.environment == "dev" expiring at T.
	deadline := currentNow.Add(30 * time.Minute)
	cond := `resource.environment == "dev"`
	binding, err := q.CreateBinding(ctx, iamsql.CreateBindingParams{
		PrincipalKind:    string(iam.PrincipalUser),
		UserID:           &aliceID,
		RoleID:           iam.RoleIDApplicationWriter,
		ScopeType:        string(iam.ScopeTeam),
		ScopeTeamSlug:    &payments,
		ConditionCel:     &cond,
		ExpiresAt:        pgtype.Timestamptz{Time: deadline, Valid: true},
		Source:           string(iam.BindingSourceManual),
		IssuedByKind:     string(iam.PrincipalUser),
		IssuedByIdentity: "tadmin@example.com",
		IssuedByUserID:   &tenantAdminID,
	})
	if err != nil {
		t.Fatalf("CreateBinding: %v", err)
	}
	if _, err := q.InsertBindingLimit(ctx, iamsql.InsertBindingLimitParams{
		BindingID:         binding.ID,
		Permission:        string(application.PermissionUpdate),
		LimitScopeType:    string(iam.ScopeTeam),
		LimitTeamSlug:     &payments,
		LimitConditionCel: &cond,
		MaxExpiresAt:      pgtype.Timestamptz{Time: deadline, Valid: true},
	}); err != nil {
		t.Fatalf("InsertBindingLimit: %v", err)
	}

	var emptyLabels []*model.ResourceLabel
	devUpdate, _ := iam.UpdateResourceCheck(application.PermissionUpdate, payments, "dev", application.TargetKindApplication, "checkout", nil, &emptyLabels, "1")
	prodUpdate, _ := iam.UpdateResourceCheck(application.PermissionUpdate, payments, "prod", application.TargetKindApplication, "checkout", nil, &emptyLabels, "1")

	// Immediately before T: Alice is a direct member and allowed in dev, denied in prod.
	currentNow = deadline.Add(-time.Nanosecond)
	if ok, err := iam.IsDirectTeamMember(ctx, alice, payments); err != nil || !ok {
		t.Errorf("expected Alice to be direct team member at T - 1ns: ok=%v err=%v", ok, err)
	}
	if err := iam.AuthorizePrincipal(ctx, alice, devUpdate); err != nil {
		t.Errorf("expected Alice dev update allowed at T - 1ns: %v", err)
	}
	if err := iam.AuthorizePrincipal(ctx, alice, prodUpdate); !errors.Is(err, iam.ErrPermissionDenied) {
		t.Errorf("expected Alice prod update denied: %v", err)
	}

	// At exact instant T: Alice is denied and direct membership ends.
	currentNow = deadline
	if ok, err := iam.IsDirectTeamMember(ctx, alice, payments); err != nil || ok {
		t.Errorf("expected Alice direct team membership to end at T: ok=%v err=%v", ok, err)
	}
	if err := iam.AuthorizePrincipal(ctx, alice, devUpdate); !errors.Is(err, iam.ErrPermissionDenied) {
		t.Errorf("expected Alice dev update denied at T: %v", err)
	}

	// Unconfigured store surfaces ErrEvaluationFailed, never fallback allow.
	if _, err := iam.Evaluate(baseCtx, iam.UserPrincipal(uuid.New(), "x@example.com"), devUpdate); err != nil {
		// baseCtx has iam.NewContext from startIAMTestDatabase; test raw context without store:
	}
	if err := iam.AuthorizePrincipal(t.Context(), alice, devUpdate); !errors.Is(err, iam.ErrEvaluationFailed) {
		t.Errorf("expected ErrEvaluationFailed when store missing from context, got %v", err)
	}
}
