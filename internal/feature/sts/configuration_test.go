package sts

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/nais/api/internal/feature"
	fakekube "github.com/nais/api/internal/kubernetes/fake"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestConfigurationIsScopedToOneEnvironment(t *testing.T) {
	dev := newClient(t)
	prod := newClient(t)
	ctx := WithClients(t.Context(), map[string]dynamic.Interface{"dev": dev, "prod": prod})

	initial, err := Get(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if initial.Revision != "1" || len(initial.ExternalSubjectTokenIssuers) != 0 {
		t.Fatalf("unexpected starting configuration: %+v", initial)
	}

	discoveryURL := "https://oidc.example.com/.well-known/openid-configuration"
	input := UpdateStsConfigurationInput{
		Environment: "dev", Revision: initial.Revision,
		ExternalSubjectTokenIssuers: []*StsIssuerInput{
			{Alias: "oidc-mock", IssuerURL: "https://identity.example.com:443/mock/"},
			{Alias: "identity", IssuerURL: "https://identity.example.com", DiscoveryURL: &discoveryURL},
		},
	}
	saved, changed, err := Update(ctx, input)
	if err != nil || len(changed) == 0 {
		t.Fatalf("expected changed configuration: %v, %v", changed, err)
	}
	if diff := cmp.Diff([]*StsIssuer{
		{Alias: "identity", IssuerURL: "https://identity.example.com", DiscoveryURL: &discoveryURL},
		{Alias: "oidc-mock", IssuerURL: "https://identity.example.com:443/mock/"},
	}, saved.ExternalSubjectTokenIssuers); diff != "" {
		t.Fatalf("saved issuers mismatch (-want +got):\n%s", diff)
	}
	obj, err := dev.Resource(configMaps).Namespace(Namespace).Get(ctx, ConfigMapName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	data, _, err := unstructured.NestedStringMap(obj.Object, "data")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(map[string]string{
		"unrelated":  "keep this",
		overridesKey: "authorizationServer:\n    externalIssuers:\n        identity:\n            issuer: https://identity.example.com\n            discoveryUrl: https://oidc.example.com/.well-known/openid-configuration\n        oidc-mock:\n            issuer: https://identity.example.com:443/mock/\n",
	}, data); diff != "" {
		t.Fatalf("stored data mismatch (-want +got):\n%s", diff)
	}
	other, err := Get(ctx, "prod")
	if err != nil || len(other.ExternalSubjectTokenIssuers) != 0 {
		t.Fatalf("other environment was changed: %+v, %v", other, err)
	}

	dev.ClearActions()
	input.Revision = saved.Revision
	slices.Reverse(input.ExternalSubjectTokenIssuers)
	unchanged, changed, err := Update(ctx, input)
	if err != nil || len(changed) != 0 || unchanged.Revision != saved.Revision {
		t.Fatalf("resaving the same issuers should keep the revision: %+v, %v, %v", unchanged, changed, err)
	}
	for _, action := range dev.Actions() {
		if action.GetVerb() != "get" {
			t.Errorf("unchanged save issued %s", action.GetVerb())
		}
	}

	input.ExternalSubjectTokenIssuers[0].DiscoveryURL = nil // Remove only the discovery override.
	updated, changed, err := Update(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if updated.ExternalSubjectTokenIssuers[0].DiscoveryURL != nil {
		t.Fatalf("discovery-only edit was not saved: %+v", updated)
	}
	wantChanges := []*feature.FeatureSettingsUpdatedField{{Field: "externalSubjectTokenIssuers.identity[discoveryURL]", OldValue: &discoveryURL}}
	if diff := cmp.Diff(wantChanges, changed); diff != "" {
		t.Errorf("unexpected discovery changes (-want +got):\n%s", diff)
	}

	input.Revision = updated.Revision
	input.ExternalSubjectTokenIssuers = nil
	cleared, changed, err := Update(ctx, input)
	if err != nil || len(changed) == 0 || len(cleared.ExternalSubjectTokenIssuers) != 0 {
		t.Fatalf("could not clear the configuration: %+v, %v", cleared, err)
	}
	obj, err = dev.Resource(configMaps).Namespace(Namespace).Get(ctx, ConfigMapName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	encoded, found, err := unstructured.NestedString(obj.Object, "data", overridesKey)
	if err != nil || !found || encoded != "authorizationServer:\n    externalIssuers: {}\n" {
		t.Fatalf("clearing must emit an explicit empty STS override, got %q, %v", encoded, err)
	}
}

func TestMissingConfigurationIsEmptyUntilFirstSave(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	client := fakekube.NewDynamicClient(scheme)
	ctx := WithClients(t.Context(), map[string]dynamic.Interface{"dev": client})
	resource := client.Resource(configMaps).Namespace(Namespace)

	initial, err := Get(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if initial.Revision != missingRevision || initial.ExternalSubjectTokenIssuers == nil || len(initial.ExternalSubjectTokenIssuers) != 0 {
		t.Fatalf("expected an empty configuration, got %+v", initial)
	}
	if _, err := resource.Get(ctx, ConfigMapName, metav1.GetOptions{}); !k8serrors.IsNotFound(err) {
		t.Fatalf("read should not create a ConfigMap: %v", err)
	}
	if _, _, err := Update(ctx, UpdateStsConfigurationInput{Environment: "dev", Revision: "1"}); !errors.Is(err, errStaleConfiguration) {
		t.Fatalf("saving a previously deleted configuration should conflict, got %v", err)
	}

	input := UpdateStsConfigurationInput{
		Environment: "dev", Revision: initial.Revision,
		ExternalSubjectTokenIssuers: []*StsIssuerInput{{Alias: "identity", IssuerURL: "https://identity.example.com/"}},
	}
	saved, changed, err := Update(ctx, input)
	if err != nil || len(changed) == 0 {
		t.Fatalf("first save should report a change: %v, %v", changed, err)
	}
	if saved.Revision == "" || saved.Revision == missingRevision {
		t.Fatalf("expected the new ConfigMap's revision, got %q", saved.Revision)
	}
	obj, err := resource.Get(ctx, ConfigMapName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := obj.GetLabels()[managedLabel]; got != "true" {
		t.Errorf("tenant-managed label = %q, want true", got)
	}
	encoded, found, err := unstructured.NestedString(obj.Object, "data", "config.yaml")
	if err != nil || !found || encoded != "authorizationServer:\n    externalIssuers:\n        identity:\n            issuer: https://identity.example.com/\n" {
		t.Fatalf("first save must write the STS override file, got %q, %v", encoded, err)
	}

	// Another editor opened the same empty configuration before the first save.
	input.ExternalSubjectTokenIssuers = nil
	if _, _, err := Update(ctx, input); !errors.Is(err, errStaleConfiguration) {
		t.Fatalf("concurrent first save should conflict, got %v", err)
	}
	current, err := Get(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(saved, current); diff != "" {
		t.Fatalf("concurrent save changed the configuration (-want +got):\n%s", diff)
	}

	input.Revision = saved.Revision
	if cleared, changed, err := Update(ctx, input); err != nil || len(changed) == 0 || len(cleared.ExternalSubjectTokenIssuers) != 0 {
		t.Fatalf("could not update the newly created configuration: %+v, %v", cleared, err)
	}
}

func TestUnmanagedConfigurationIsNotAccessible(t *testing.T) {
	client := newClient(t)
	ctx := WithClients(t.Context(), map[string]dynamic.Interface{"dev": client})
	resource := client.Resource(configMaps).Namespace(Namespace)
	obj, err := resource.Get(ctx, ConfigMapName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	obj.SetLabels(map[string]string{managedLabel: "false"})
	if _, err := resource.Update(ctx, obj, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := Get(ctx, "dev"); err == nil || !strings.Contains(err.Error(), "not marked as tenant-managed") {
		t.Errorf("read should reject unmanaged configuration, got %v", err)
	}
	if _, _, err := Update(ctx, UpdateStsConfigurationInput{Environment: "dev", Revision: obj.GetResourceVersion()}); err == nil || !strings.Contains(err.Error(), "not marked as tenant-managed") {
		t.Errorf("save should reject unmanaged configuration, got %v", err)
	}
	after, err := resource.Get(ctx, ConfigMapName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(obj.Object, after.Object); diff != "" {
		t.Errorf("unmanaged ConfigMap was modified (-want +got):\n%s", diff)
	}
}

func TestStaleRevisionIsRejected(t *testing.T) {
	dev := newClient(t)
	dev.PrependReactor("patch", "configmaps", func(action k8stesting.Action) (bool, runtime.Object, error) {
		patch := action.(k8stesting.PatchAction)
		if !strings.Contains(string(patch.GetPatch()), `"resourceVersion":"1"`) {
			t.Errorf("patch does not carry the revision: %s", patch.GetPatch())
		}
		return true, nil, k8serrors.NewConflict(configMaps.GroupResource(), ConfigMapName, errors.New("stale revision"))
	})
	ctx := WithClients(t.Context(), map[string]dynamic.Interface{"dev": dev})
	_, _, err := Update(ctx, UpdateStsConfigurationInput{Environment: "dev", Revision: "1"})
	if !errors.Is(err, errStaleConfiguration) {
		t.Fatalf("expected a conflict with reload instructions, got %v", err)
	}
}

func TestReadStsOverrides(t *testing.T) {
	for _, tc := range []struct {
		name      string
		yaml      string
		want      []*StsIssuer
		wantError bool
	}{
		{name: "empty file", want: []*StsIssuer{}},
		{name: "no issuer override", yaml: "authorizationServer: {}", want: []*StsIssuer{}},
		{
			name: "STS override file",
			yaml: "authorizationServer:\n  externalIssuers:\n    identity:\n      issuer: https://identity.example.com:443/mock/\n",
			want: []*StsIssuer{{Alias: "identity", IssuerURL: "https://identity.example.com:443/mock/"}},
		},
		{name: "invalid issuer mapping", yaml: "authorizationServer:\n  externalIssuers: [identity]", wantError: true},
		{name: "unknown field", yaml: "authorizationServer:\n  externalIssuer: {}", wantError: true},
		{name: "multiple documents", yaml: "authorizationServer: {}\n---\n{}", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			obj := &unstructured.Unstructured{Object: map[string]any{"data": map[string]any{overridesKey: tc.yaml}}}
			obj.SetLabels(map[string]string{managedLabel: "true"})
			got, err := fromConfigMap(obj)
			if tc.wantError {
				if err == nil {
					t.Fatal("expected invalid STS overrides to be rejected")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tc.want, got.ExternalSubjectTokenIssuers); diff != "" {
				t.Errorf("issuer mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestUpdatedIssuerFields(t *testing.T) {
	previous := map[string]externalIssuer{
		"replace": {IssuerURL: "https://identity.example.com/old/"},
		"remove":  {IssuerURL: "https://identity.example.com/removed"},
		"same":    {IssuerURL: "https://identity.example.com/same"},
		"invalid": {IssuerURL: "https://identity.example.com/?credential=secret"},
	}
	current := map[string]externalIssuer{
		"replace": {IssuerURL: "https://identity.example.com:443/new/"},
		"add":     {IssuerURL: "https://identity.example.com/added"},
		"same":    previous["same"],
	}
	want := []*feature.FeatureSettingsUpdatedField{
		{Field: "externalSubjectTokenIssuers.add", NewValue: new(current["add"].IssuerURL)},
		{Field: "externalSubjectTokenIssuers.invalid"},
		{Field: "externalSubjectTokenIssuers.remove", OldValue: new(previous["remove"].IssuerURL)},
		{Field: "externalSubjectTokenIssuers.replace", OldValue: new(previous["replace"].IssuerURL), NewValue: new(current["replace"].IssuerURL)},
	}
	if diff := cmp.Diff(want, updatedIssuerFields(previous, current)); diff != "" {
		t.Errorf("unexpected issuer changes (-want +got):\n%s", diff)
	}
	want = []*feature.FeatureSettingsUpdatedField{{Field: "externalSubjectTokenIssuers", NewValue: new("{}")}}
	if diff := cmp.Diff(want, updatedIssuerFields(nil, map[string]externalIssuer{})); diff != "" {
		t.Errorf("unexpected empty override change (-want +got):\n%s", diff)
	}
}

func TestValidateIssuers(t *testing.T) {
	for _, tc := range []struct {
		name    string
		issuers []*StsIssuerInput
	}{
		{"invalid alias", []*StsIssuerInput{{Alias: "bad alias", IssuerURL: "https://example.com"}}},
		{"duplicate alias", []*StsIssuerInput{{Alias: "same", IssuerURL: "https://example.com"}, {Alias: "same", IssuerURL: "https://other.example.com"}}},
		{"relative URL", []*StsIssuerInput{{Alias: "identity", IssuerURL: "/issuer"}}},
		{"HTTP URL", []*StsIssuerInput{{Alias: "identity", IssuerURL: "http://example.com"}}},
		{"credentials", []*StsIssuerInput{{Alias: "identity", IssuerURL: "https://foo@example.com"}}},
		{"query", []*StsIssuerInput{{Alias: "identity", IssuerURL: "https://example.com?issuer=other"}}},
		{"fragment", []*StsIssuerInput{{Alias: "identity", IssuerURL: "https://example.com#fragment"}}},
		{"invalid discovery URL", []*StsIssuerInput{{Alias: "identity", IssuerURL: "https://example.com", DiscoveryURL: new("http://example.com/.well-known/openid-configuration")}}},
		{"too many", make([]*StsIssuerInput, maxIssuers+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := validateIssuers(tc.issuers); err == nil {
				t.Error("expected invalid issuers to be rejected")
			}
		})
	}
}

func newClient(t *testing.T) *fake.FakeDynamicClient {
	t.Helper()
	return fake.NewSimpleDynamicClient(runtime.NewScheme(), &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": map[string]any{
			"namespace":       Namespace,
			"name":            ConfigMapName,
			"resourceVersion": "1",
			"labels":          map[string]any{managedLabel: "true"},
		},
		"data": map[string]any{"unrelated": "keep this"},
	}})
}
