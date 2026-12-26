package sts

import (
	"testing"
	"time"

	"github.com/nais/api/internal/kubernetes"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/fake"
)

func TestRestartTargetsOnlyAuthserverInSelectedEnvironment(t *testing.T) {
	dev := fake.NewSimpleDynamicClient(runtime.NewScheme(),
		stsDeployment("custom-release-sts", ConfigMapName), stsDeployment("another-service", "different-config"))
	prod := fake.NewSimpleDynamicClient(runtime.NewScheme(), stsDeployment("custom-release-sts", ConfigMapName))
	ctx := WithClients(t.Context(), map[string]dynamic.Interface{"dev": dev, "prod": prod})

	if err := Restart(ctx, "dev"); err != nil {
		t.Fatal(err)
	}
	if len(prod.Actions()) != 0 {
		t.Fatal("restart touched the wrong environment")
	}

	deployments := dev.Resource(kubernetes.Deployments).Namespace(Namespace)
	obj, err := deployments.Get(ctx, "custom-release-sts", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	annotations, _, err := unstructured.NestedStringMap(obj.Object, "spec", "template", "metadata", "annotations")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := time.Parse(time.RFC3339Nano, annotations["kubectl.kubernetes.io/restartedAt"]); err != nil {
		t.Errorf("expected rollout restart annotation: %v", err)
	}
	if annotations["unrelated"] != "preserve" {
		t.Error("restart removed an unrelated annotation")
	}
	other, err := deployments.Get(ctx, "another-service", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	annotations, _, err = unstructured.NestedStringMap(other.Object, "spec", "template", "metadata", "annotations")
	if _, found := annotations["kubectl.kubernetes.io/restartedAt"]; err != nil || found {
		t.Fatalf("unexpected restart of another deployment: %v, %v", annotations, err)
	}
}

func TestRestartRequiresOneConfiguredAuthserver(t *testing.T) {
	for _, tc := range []struct {
		name string
		objs []runtime.Object
	}{
		{"overrides not configured", []runtime.Object{stsDeployment("sts", "different-config")}},
		{"ambiguous target", []runtime.Object{stsDeployment("sts-one", ConfigMapName), stsDeployment("sts-two", ConfigMapName)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := fake.NewSimpleDynamicClient(runtime.NewScheme(), tc.objs...)
			ctx := WithClients(t.Context(), map[string]dynamic.Interface{"dev": client})
			if err := Restart(ctx, "dev"); err == nil {
				t.Fatal("expected a restart error")
			}
			for _, action := range client.Actions() {
				if action.GetVerb() == "patch" {
					t.Error("restart must not patch an unconfigured or ambiguous deployment")
				}
			}
		})
	}
}

func stsDeployment(name, configMap string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1",
		"kind":       "Deployment",
		"metadata":   map[string]any{"name": name, "namespace": Namespace},
		"spec": map[string]any{"template": map[string]any{
			"metadata": map[string]any{"annotations": map[string]any{"unrelated": "preserve"}},
			"spec": map[string]any{
				"volumes": []any{map[string]any{
					"name": "config-overrides", "configMap": map[string]any{"name": configMap},
				}},
				"containers": []any{map[string]any{
					"name": "sts",
					"volumeMounts": []any{map[string]any{
						"name": "config-overrides", "mountPath": "/etc/sts-overrides",
					}},
					"env": []any{map[string]any{
						"name": "CONFIG_OVERRIDES_FILE", "value": "/etc/sts-overrides/config.yaml",
					}},
				}},
			},
		}},
	}}
}
