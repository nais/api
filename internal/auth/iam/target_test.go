package iam_test

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/nais/api/internal/auth/iam"
	_ "github.com/nais/api/internal/auth/iamcatalog"
	"github.com/nais/api/internal/environmentmapper"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/workload/application"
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

	wantRESTCheck := gqlCheck
	wantRESTCheck.TeamBindingOnly = true
	if diff := cmp.Diff(wantRESTCheck, restCheck); diff != "" {
		t.Errorf("REST and GraphQL CheckRequest mismatch (-gql +rest):\n%s", diff)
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
