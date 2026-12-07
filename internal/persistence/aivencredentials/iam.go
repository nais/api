package aivencredentials

import (
	"context"
	"strings"

	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/kubernetes/watcher"
	"github.com/nais/api/internal/slug"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func ServiceAccessCheck[T watcher.Object](ctx context.Context, perm iam.Permission, kind iam.TargetKind, teamSlug slug.Slug, environment, name, prefix string, native, legacy *watcher.Watcher[T]) (iam.CheckRequest, error) {
	name = strings.TrimPrefix(name, prefix)
	get := func(w *watcher.Watcher[T], resourceName string) (*unstructured.Unstructured, error) {
		client, err := w.SystemAuthenticatedClient(ctx, environment)
		if err != nil {
			return nil, err
		}
		obj, err := client.Namespace(teamSlug.String()).Get(ctx, resourceName, metav1.GetOptions{})
		if k8serrors.IsNotFound(err) {
			return nil, nil
		}
		return obj, err
	}

	var nativeObj *unstructured.Unstructured
	if !strings.HasPrefix(name, prefix) {
		var err error
		nativeObj, err = get(native, name)
		if err != nil {
			return iam.CheckRequest{}, err
		}
	}
	legacyObj, err := get(legacy, prefix+name)
	if err != nil {
		return iam.CheckRequest{}, err
	}
	switch {
	case nativeObj != nil && legacyObj == nil:
		return iam.ExistingResourceCheck(perm, teamSlug, environment, kind, name, nativeObj.GetLabels(), "")
	case legacyObj != nil && nativeObj == nil:
		return iam.ExistingResourceCheck(perm, teamSlug, environment, kind, name, legacyObj.GetLabels(), "")
	default:
		return iam.UnresolvedLabelsCheck(perm, teamSlug, environment, kind, name)
	}
}
