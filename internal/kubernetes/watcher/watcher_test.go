package watcher

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestProjectFieldsDoesNotMutateCachedObject(t *testing.T) {
	cached := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"name": "app", "namespace": "team",
			"labels":      map[string]any{"component": "backend"},
			"annotations": map[string]any{"example.com/annotation": "retained"},
		},
		"spec": map[string]any{
			"image": "repo/app:spec",
			"env":   []any{map[string]any{"name": "CONFIG", "value": "value"}},
		},
		"status": map[string]any{"effectiveImage": "repo/app:effective"},
	}}
	before := cached.DeepCopy()
	projected, err := projectFields(cached, [][]string{
		{"metadata", "labels"}, {"spec", "image"}, {"status", "effectiveImage"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"metadata": map[string]any{
			"name": "app", "namespace": "team", "labels": map[string]any{"component": "backend"},
		},
		"spec":   map[string]any{"image": "repo/app:spec"},
		"status": map[string]any{"effectiveImage": "repo/app:effective"},
	}
	if diff := cmp.Diff(want, projected.Object); diff != "" {
		t.Fatalf("projected object (-want +got):\n%s", diff)
	}
	if err := unstructured.SetNestedField(projected.Object, "changed", "metadata", "labels", "component"); err != nil {
		t.Fatal(err)
	}
	if err := unstructured.SetNestedField(projected.Object, "repo/app:changed", "spec", "image"); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(before.Object, cached.Object); diff != "" {
		t.Errorf("projection mutated cached object (-before +after):\n%s", diff)
	}
}

func TestProjectFieldsRejectsInvalidSelectedField(t *testing.T) {
	obj := &unstructured.Unstructured{Object: map[string]any{"spec": "invalid"}}
	if _, err := projectFields(obj, [][]string{{"spec", "image"}}); err == nil {
		t.Fatal("invalid image field was silently omitted")
	}
}
