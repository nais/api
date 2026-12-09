package iam_test

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/google/uuid"
	"github.com/nais/api/internal/auth/iam"
	_ "github.com/nais/api/internal/auth/iamcatalog"
	"github.com/nais/api/internal/environmentmapper"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/workload/application"
	"github.com/nais/api/internal/workload/config"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestRESTAndGraphQLTargetEquivalenceAndAntiSpoofing(t *testing.T) {
	environmentmapper.SetMapping(environmentmapper.EnvironmentMapping{
		"dev-gcp": "dev",
	})
	t.Cleanup(func() {
		environmentmapper.SetMapping(nil)
	})

	routeTeam := slug.Slug("payments")

	persistedK8sLabels := map[string]string{
		"team":                          "spoofed-other-team",
		"app":                           "spoofed-app",
		"nais.io/internal":              "secret-flag",
		"app.kubernetes.io/managed-by":  "console",
		"euthanaisa.nais.io/kill-after": "2026-12-01",
		"priority":                      "high",
		"cost-center":                   "123",
	}

	beforeObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "nais.io/v1alpha1",
			"kind":       "Application",
			"metadata": map[string]any{
				"name":            "checkout",
				"namespace":       "payments",
				"resourceVersion": "42",
				"labels": map[string]any{
					"team":                          "spoofed-other-team",
					"app":                           "spoofed-app",
					"nais.io/internal":              "secret-flag",
					"app.kubernetes.io/managed-by":  "console",
					"euthanaisa.nais.io/kill-after": "2026-12-01",
					"priority":                      "high",
					"cost-center":                   "123",
				},
			},
		},
	}

	// Desired manifest attempts to spoof metadata.namespace, team label, and managed-by=helm (which IS visible per labels.go!).
	desiredObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "nais.io/v1alpha1",
			"kind":       "Application",
			"metadata": map[string]any{
				"name":      "checkout",
				"namespace": "victim-team",
				"labels": map[string]any{
					"team":                         "victim-team",
					"nais.io/injected":             "ignored",
					"app.kubernetes.io/managed-by": "console",
					"priority":                     "high",
					"cost-center":                  "456",
				},
			},
		},
	}

	restCheck, err := iam.ResolveApplyCheck(routeTeam, "dev-gcp", beforeObj, desiredObj)
	if err != nil {
		t.Fatalf("ResolveApplyCheck: %v", err)
	}

	desiredGraphLabels := []*model.ResourceLabel{
		{Key: "priority", Value: "high"},
		{Key: "cost-center", Value: "456"},
	}
	gqlCheck, err := iam.UpdateResourceCheck(
		application.PermissionUpdate,
		routeTeam,
		"dev",
		application.TargetKindApplication,
		"checkout",
		persistedK8sLabels,
		&desiredGraphLabels,
		"42",
	)
	if err != nil {
		t.Fatalf("UpdateResourceCheck: %v", err)
	}

	if restCheck.Permission != iam.PermissionKubernetesResourcesApply {
		t.Errorf("REST apply permission = %q", restCheck.Permission)
	}
	gqlCheck.Permission = iam.PermissionKubernetesResourcesApply
	if diff := cmp.Diff(gqlCheck, restCheck, cmpopts.IgnoreUnexported(iam.CheckRequest{})); diff != "" {
		t.Errorf("REST and GraphQL target attributes differ (-gql +rest):\n%s", diff)
	}

	if restCheck.Before.Team != "payments" || restCheck.After.Team != "payments" {
		t.Errorf("manifest namespace spoofed team evaluation: before=%q after=%q", restCheck.Before.Team, restCheck.After.Team)
	}
	if restCheck.Before.Environment != "dev" || restCheck.After.Environment != "dev" {
		t.Errorf("environment not canonicalized: before=%q after=%q", restCheck.Before.Environment, restCheck.After.Environment)
	}
	if _, leaked := restCheck.Before.Labels["nais.io/internal"]; leaked {
		t.Error("hidden nais.io/* label leaked into Before.Labels")
	}
	if _, leaked := restCheck.Before.Labels["app.kubernetes.io/managed-by"]; leaked {
		t.Error("hidden app.kubernetes.io/managed-by=console label leaked into Before.Labels")
	}
}

func TestSharedApplyPermissionRespectsScopeAndResourceStates(t *testing.T) {
	payments := slug.Slug("payments")
	member := iam.UserPrincipal(uuid.New(), "deployer@example.com")
	roleID := uuid.New()
	condition := `resource.environment == "dev" && resource.labels["tier"] == "normal"`
	obj := func(apiVersion, kind, tier string) *unstructured.Unstructured {
		obj := &unstructured.Unstructured{}
		obj.SetAPIVersion(apiVersion)
		obj.SetKind(kind)
		obj.SetName("example")
		obj.SetLabels(map[string]string{"tier": tier})
		return obj
	}
	app := obj("nais.io/v1alpha1", "Application", "normal")
	appRestricted := obj("nais.io/v1alpha1", "Application", "restricted")
	configMap := obj("v1", "ConfigMap", "normal")
	image := obj("nais.io/v1", "Image", "normal")
	secret := obj("v1", "Secret", "normal")

	for _, tt := range []struct {
		name        string
		team        slug.Slug
		env         string
		old, new    *unstructured.Unstructured
		permission  iam.Permission
		wantAllowed bool
	}{
		{"create application", payments, "dev", nil, app, iam.PermissionKubernetesResourcesApply, true},
		{"update config map", payments, "dev", configMap, configMap, iam.PermissionKubernetesResourcesApply, true},
		{"update image via apply", payments, "dev", image, image, iam.PermissionKubernetesResourcesApply, true},
		{"app update grant cannot apply image manifests", payments, "dev", image, image, application.PermissionUpdate, false},
		{"deny different team", "billing", "dev", nil, app, iam.PermissionKubernetesResourcesApply, false},
		{"deny different environment", payments, "prod", nil, app, iam.PermissionKubernetesResourcesApply, false},
		{"deny restricted existing state", payments, "dev", appRestricted, app, iam.PermissionKubernetesResourcesApply, false},
		{"deny restricted desired state", payments, "dev", app, appRestricted, iam.PermissionKubernetesResourcesApply, false},
		{"deny secret", payments, "dev", nil, secret, iam.PermissionKubernetesResourcesApply, false},
		{"existing app create grant", payments, "dev", nil, app, application.PermissionCreate, true},
		{"existing app update grant", payments, "dev", app, app, application.PermissionUpdate, true},
		{"app create grant cannot update", payments, "dev", app, app, application.PermissionCreate, false},
		{"app create grant cannot create a config map", payments, "dev", nil, configMap, application.PermissionCreate, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req, err := iam.ResolveApplyCheck(tt.team, tt.env, tt.old, tt.new)
			if err != nil {
				t.Fatal(err)
			}
			snapshot := iam.PolicySnapshot{
				Bindings: []*iam.Binding{{
					ID: uuid.New(), PrincipalKind: iam.PrincipalUser, UserID: &member.UserID,
					RoleID: roleID, ScopeType: iam.ScopeTeam, ScopeTeamSlug: &payments, ConditionCEL: &condition,
				}},
				Roles: map[uuid.UUID]*iam.RoleDefinition{roleID: {Permissions: []iam.Permission{tt.permission}}},
			}
			graphQL, err := iam.CreateResourceCheck(config.PermissionCreate, payments, "dev", config.TargetKindConfig, "example",
				[]*model.ResourceLabel{{Key: "tier", Value: "normal"}})
			if err != nil {
				t.Fatal(err)
			}
			decisions, err := iam.EvaluateSnapshot(t.Context(), member, []iam.CheckRequest{req, graphQL}, snapshot)
			if err != nil {
				t.Fatal(err)
			}
			if decisions[0].Allowed != tt.wantAllowed {
				t.Errorf("REST apply allowed = %t, want %t", decisions[0].Allowed, tt.wantAllowed)
			}
			if decisions[1].Allowed {
				t.Error("the grant unexpectedly authorized GraphQL config creation")
			}
		})
	}
}

func TestLabelProjectionManagedByNonConsoleRemainsVisible(t *testing.T) {
	// Per internal/graph/model/labels.go, app.kubernetes.io/managed-by is only hidden when value == "console".
	visible := iam.VisibleLabelsFromK8s(map[string]string{
		"app.kubernetes.io/managed-by": "helm",
		"app":                          "hidden",
	})
	want := map[string]string{
		"app.kubernetes.io/managed-by": "helm",
	}
	if diff := cmp.Diff(want, visible); diff != "" {
		t.Errorf("VisibleLabelsFromK8s mismatch (-want +got):\n%s", diff)
	}
}

func TestEmptyVsUnresolvedLabelsDistinguished(t *testing.T) {
	emptyCreate, err := iam.CreateResourceCheck(
		application.PermissionCreate,
		"payments",
		"dev",
		application.TargetKindApplication,
		"checkout",
		nil,
	)
	if err != nil {
		t.Fatalf("CreateResourceCheck: %v", err)
	}
	if !emptyCreate.After.LabelsResolved || len(emptyCreate.After.Labels) != 0 {
		t.Errorf("expected known-empty resolved labels, got %+v", emptyCreate.After)
	}

	unresolved, err := iam.UnresolvedLabelsCheck(
		application.PermissionCreate,
		"payments",
		"dev",
		application.TargetKindApplication,
		"checkout",
	)
	if err != nil {
		t.Fatalf("UnresolvedLabelsCheck: %v", err)
	}
	if unresolved.After.LabelsResolved {
		t.Errorf("expected LabelsResolved=false for unresolved target, got %+v", unresolved.After)
	}

	// Reserved label keys in GraphQL create input must be rejected.
	_, err = iam.CreateResourceCheck(
		application.PermissionCreate,
		"payments",
		"dev",
		application.TargetKindApplication,
		"checkout",
		[]*model.ResourceLabel{{Key: "nais.io/reserved", Value: "bad"}},
	)
	if !errors.Is(err, iam.ErrInvalidTarget) {
		t.Errorf("expected ErrInvalidTarget for reserved label key, got %v", err)
	}
}
