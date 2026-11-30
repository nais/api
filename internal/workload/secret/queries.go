// Package secret provides operations for managing Kubernetes secrets.
//
// Secret operations use different Kubernetes clients based on security requirements:
//
// SystemAuthenticatedClient (nais-api service account):
//   - List/Get secret metadata and keys
//   - Create secrets
//   - Add/Update/Remove secret values (using JSON Patch - never reads values)
//   - Delete secrets
//   - Allows admin bypass - admins can manage secrets in any team
//
// ImpersonatedClient (user's RBAC):
//   - Read secret values via viewSecretValues mutation
//   - Requires user to be team member (no admin bypass)
//   - Creates temporary RBAC, uses impersonation for defense in depth
//   - All access is audited via activity log
package secret

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/environmentmapper"
	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/kubernetes"
	"github.com/nais/api/internal/kubernetes/watcher"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/workload"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"
)

func ListForWorkload(ctx context.Context, teamSlug slug.Slug, environmentName string, w workload.Workload, page *pagination.Pagination) (*SecretConnection, error) {
	secretNames := w.GetSecrets()
	allSecrets := watcher.Objects(fromContext(ctx).Watcher().GetByNamespace(teamSlug.String(), watcher.InCluster(environmentName)))

	ret := make([]*Secret, 0, len(allSecrets))
	for _, s := range allSecrets {
		if slices.Contains(secretNames, s.Name) {
			ret = append(ret, s)
		}
	}

	SortFilter.Sort(ctx, ret, "NAME", model.OrderDirectionAsc)
	paginated := pagination.Slice(ret, page)
	conn := pagination.NewConnection(paginated, page, len(ret))
	return pagination.NewFacetableConnection(conn, ret, (*SecretFilter)(nil)), nil
}

func ListForTeam(ctx context.Context, teamSlug slug.Slug, page *pagination.Pagination, orderBy *SecretOrder, filter *SecretFilter) (*SecretConnection, error) {
	allSecrets := watcher.Objects(fromContext(ctx).Watcher().GetByNamespace(teamSlug.String()))

	if orderBy == nil {
		orderBy = &SecretOrder{
			Field:     "NAME",
			Direction: model.OrderDirectionAsc,
		}
	}

	return SortFilter.PaginatedList(ctx, allSecrets, page, orderBy.Field, orderBy.Direction, filter), nil
}

func CountForTeam(ctx context.Context, teamSlug slug.Slug) int {
	return len(fromContext(ctx).Watcher().GetByNamespace(teamSlug.String()))
}

func Get(ctx context.Context, teamSlug slug.Slug, environment, name string) (*Secret, error) {
	secret, err := fromContext(ctx).Watcher().Get(environment, teamSlug.String(), name)
	if err != nil {
		return nil, err
	}
	return secret, nil
}

func GetByIdent(ctx context.Context, id ident.Ident) (*Secret, error) {
	teamSlug, env, name, err := parseIdent(id)
	if err != nil {
		return nil, err
	}
	return Get(ctx, teamSlug, env, name)
}

// GetSecretKeys returns only the key names from a secret using the cached data.
// This does not require elevation as it does not return the actual values.
// The keys are stored in an annotation by the transformer during caching.
func GetSecretKeys(ctx context.Context, teamSlug slug.Slug, environmentName, name string) ([]string, error) {
	secret, err := fromContext(ctx).Watcher().Get(environmentName, teamSlug.String(), name)
	if err != nil {
		return nil, err
	}

	return secret.Keys, nil
}

// GetSecretValues returns the secret values using an impersonated client.
// This requires elevation as it returns the actual secret values.
func GetSecretValues(ctx context.Context, teamSlug slug.Slug, environmentName, name string) ([]*SecretValue, error) {
	client, err := fromContext(ctx).Client(ctx, environmentName)
	if err != nil {
		return nil, err
	}

	u, err := client.Namespace(teamSlug.String()).Get(ctx, name, v1.GetOptions{})
	if err != nil {
		return nil, err
	}

	data, _, err := unstructured.NestedStringMap(u.Object, "data")
	if err != nil {
		return nil, err
	}

	binaryKeys := getBinaryKeys(u)

	vars := make([]*SecretValue, 0, len(data))
	for k, v := range data {
		val, err := base64.StdEncoding.DecodeString(v)
		if err != nil {
			return nil, err
		}

		vars = append(vars, decodeValueFromStorage(k, val, binaryKeys))
	}

	slices.SortFunc(vars, func(a, b *SecretValue) int {
		return strings.Compare(a.Name, b.Name)
	})

	return vars, nil
}

func Create(ctx context.Context, teamSlug slug.Slug, environment, name string) (*Secret, error) {
	w := fromContext(ctx).Watcher()
	client, err := w.SystemAuthenticatedClient(ctx, environment)
	if err != nil {
		return nil, err
	}

	if nameErrs := validation.IsDNS1123Subdomain(name); len(nameErrs) > 0 {
		return nil, fmt.Errorf("invalid name %q: %s", name, strings.Join(nameErrs, ", "))
	}

	actor := authz.ActorFromContext(ctx)

	secret := &corev1.Secret{
		ObjectMeta: v1.ObjectMeta{
			Name:        name,
			Namespace:   teamSlug.String(),
			Annotations: annotations(actor.User.Identity()),
		},
		Type: corev1.SecretTypeOpaque,
	}

	kubernetes.SetManagedByConsoleLabel(secret)

	u, err := runtime.DefaultUnstructuredConverter.ToUnstructured(secret)
	if err != nil {
		return nil, err
	}

	s, err := client.Namespace(teamSlug.String()).Create(ctx, &unstructured.Unstructured{Object: u}, v1.CreateOptions{})
	if err != nil {
		if k8serrors.IsAlreadyExists(err) {
			return nil, ErrAlreadyExists
		}
		return nil, fmt.Errorf("creating secret: %w", err)
	}

	err = activitylog.Create(ctx, activitylog.CreateInput{
		Action:          activitylog.ActivityLogEntryActionCreated,
		Actor:           actor.User,
		EnvironmentName: new(environment),
		ResourceType:    activityLogEntryResourceTypeSecret,
		ResourceName:    name,
		TeamSlug:        new(teamSlug),
	})
	if err != nil {
		fromContext(ctx).log.WithError(err).Errorf("unable to create activity log entry")
	}

	retVal, ok := toGraphSecret(s, environment)
	if !ok {
		return nil, fmt.Errorf("failed to convert secret to graph secret")
	}
	return retVal, nil
}

func AddSecretValue(ctx context.Context, teamSlug slug.Slug, environment, secretName string, valueToAdd *SecretValueInput) (*Secret, error) {
	if err := validateSecretValue(valueToAdd); err != nil {
		return nil, err
	}

	w := fromContext(ctx).Watcher()
	client, err := w.SystemAuthenticatedClient(ctx, environment)
	if err != nil {
		return nil, err
	}

	// First check if the secret exists and is managed by console (without reading values)
	obj, err := client.Namespace(teamSlug.String()).Get(ctx, secretName, v1.GetOptions{})
	if err != nil {
		if k8serrors.IsNotFound(err) {
			if _, authErr := authorizeMissingSecret(ctx, PermissionUpdate, teamSlug, environment, secretName); authErr != nil {
				return nil, authErr
			}
		}
		return nil, err
	}
	ctx, err = authorizeLoadedSecretUpdate(ctx, teamSlug, environment, secretName, obj, nil)
	if err != nil {
		return nil, err
	}

	if !secretIsManagedByConsole(obj) {
		return nil, ErrUnmanaged
	}

	// Check if key already exists by looking at data keys (not values)
	data, dataExists, _ := unstructured.NestedMap(obj.Object, "data")
	if _, exists := data[valueToAdd.Name]; exists {
		return nil, apierror.Errorf("The secret already contains a secret value with the name %q.", valueToAdd.Name)
	}

	// Use JSON Patch to add the new key without reading existing values
	actor := authz.ActorFromContext(ctx)
	encodedValue, err := encodeValueForStorage(valueToAdd)
	if err != nil {
		return nil, err
	}

	// Track binary encoding in annotation for round-trip fidelity
	isBinary := valueToAdd.Encoding != nil && *valueToAdd.Encoding == ValueEncodingBase64
	extra := map[string]string{
		annotationBinaryKeys: updatedBinaryKeysAnnotation(obj, valueToAdd.Name, isBinary),
	}
	mergedAnnotations := mergeAnnotations(obj, actor.User.Identity(), extra)

	var patch []map[string]any
	if !dataExists || data == nil {
		// If /data doesn't exist, we need to create it first
		patch = []map[string]any{
			{"op": "add", "path": "/data", "value": map[string]any{valueToAdd.Name: encodedValue}},
			{"op": "replace", "path": "/metadata/annotations", "value": mergedAnnotations},
		}
	} else {
		patch = []map[string]any{
			{"op": "add", "path": "/data/" + escapeJSONPointer(valueToAdd.Name), "value": encodedValue},
			{"op": "replace", "path": "/metadata/annotations", "value": mergedAnnotations},
		}
	}

	if err := patchSecretValues(ctx, client.Namespace(teamSlug.String()), obj, patch); err != nil {
		return nil, err
	}

	err = activitylog.Create(ctx, activitylog.CreateInput{
		Action:          activityLogEntryActionAddSecretValue,
		Actor:           actor.User,
		EnvironmentName: new(environment),
		ResourceType:    activityLogEntryResourceTypeSecret,
		ResourceName:    secretName,
		TeamSlug:        new(teamSlug),
		Data: &SecretValueAddedActivityLogEntryData{
			ValueName: valueToAdd.Name,
		},
	})
	if err != nil {
		fromContext(ctx).log.WithError(err).Errorf("unable to create activity log entry")
	}

	// Re-fetch from the K8s API to return up-to-date data without waiting for the watcher cache.
	updated, err := client.Namespace(teamSlug.String()).Get(ctx, secretName, v1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("fetching updated secret: %w", err)
	}
	return secretFromAPIResponse(updated, environment)
}

func UpdateSecretValue(ctx context.Context, teamSlug slug.Slug, environment, secretName string, valueToUpdate *SecretValueInput) (*Secret, error) {
	if err := validateSecretValue(valueToUpdate); err != nil {
		return nil, err
	}

	w := fromContext(ctx).Watcher()
	client, err := w.SystemAuthenticatedClient(ctx, environment)
	if err != nil {
		return nil, err
	}

	// Check if the secret exists and is managed by console
	obj, err := client.Namespace(teamSlug.String()).Get(ctx, secretName, v1.GetOptions{})
	if err != nil {
		if k8serrors.IsNotFound(err) {
			if _, authErr := authorizeMissingSecret(ctx, PermissionUpdate, teamSlug, environment, secretName); authErr != nil {
				return nil, authErr
			}
		}
		return nil, err
	}
	ctx, err = authorizeLoadedSecretUpdate(ctx, teamSlug, environment, secretName, obj, nil)
	if err != nil {
		return nil, err
	}

	if !secretIsManagedByConsole(obj) {
		return nil, ErrUnmanaged
	}

	// Check if key exists by looking at data keys (not values)
	data, _, _ := unstructured.NestedMap(obj.Object, "data")
	if _, exists := data[valueToUpdate.Name]; !exists {
		return nil, apierror.Errorf("The secret does not contain a secret value with the name %q.", valueToUpdate.Name)
	}

	// Use JSON Patch to update the key without reading other values
	actor := authz.ActorFromContext(ctx)
	encodedValue, err := encodeValueForStorage(valueToUpdate)
	if err != nil {
		return nil, err
	}

	// Track binary encoding in annotation for round-trip fidelity
	isBinary := valueToUpdate.Encoding != nil && *valueToUpdate.Encoding == ValueEncodingBase64
	extra := map[string]string{
		annotationBinaryKeys: updatedBinaryKeysAnnotation(obj, valueToUpdate.Name, isBinary),
	}
	mergedAnnotations := mergeAnnotations(obj, actor.User.Identity(), extra)

	patch := []map[string]any{
		{"op": "replace", "path": "/data/" + escapeJSONPointer(valueToUpdate.Name), "value": encodedValue},
		{"op": "replace", "path": "/metadata/annotations", "value": mergedAnnotations},
	}

	if err := patchSecretValues(ctx, client.Namespace(teamSlug.String()), obj, patch); err != nil {
		return nil, err
	}

	err = activitylog.Create(ctx, activitylog.CreateInput{
		Action:          activityLogEntryActionUpdateSecretValue,
		Actor:           actor.User,
		EnvironmentName: new(environment),
		ResourceType:    activityLogEntryResourceTypeSecret,
		ResourceName:    secretName,
		TeamSlug:        new(teamSlug),
		Data: &SecretValueUpdatedActivityLogEntryData{
			ValueName: valueToUpdate.Name,
		},
	})
	if err != nil {
		fromContext(ctx).log.WithError(err).Errorf("unable to create activity log entry")
	}

	// Re-fetch from the K8s API to return up-to-date data without waiting for the watcher cache.
	updated, err := client.Namespace(teamSlug.String()).Get(ctx, secretName, v1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("fetching updated secret: %w", err)
	}
	return secretFromAPIResponse(updated, environment)
}

func RemoveSecretValue(ctx context.Context, teamSlug slug.Slug, environment, secretName, valueName string) (*Secret, error) {
	w := fromContext(ctx).Watcher()
	client, err := w.SystemAuthenticatedClient(ctx, environment)
	if err != nil {
		return nil, err
	}

	// Check if the secret exists and is managed by console
	obj, err := client.Namespace(teamSlug.String()).Get(ctx, secretName, v1.GetOptions{})
	if err != nil {
		if k8serrors.IsNotFound(err) {
			if _, authErr := authorizeMissingSecret(ctx, PermissionUpdate, teamSlug, environment, secretName); authErr != nil {
				return nil, authErr
			}
		}
		return nil, err
	}
	ctx, err = authorizeLoadedSecretUpdate(ctx, teamSlug, environment, secretName, obj, nil)
	if err != nil {
		return nil, err
	}

	if !secretIsManagedByConsole(obj) {
		return nil, ErrUnmanaged
	}

	// Check if key exists by looking at data keys (not values)
	data, _, _ := unstructured.NestedMap(obj.Object, "data")
	if _, exists := data[valueName]; !exists {
		return nil, apierror.Errorf("The secret does not contain a secret value with the name: %q.", valueName)
	}

	// Use JSON Patch to remove the key without reading values
	actor := authz.ActorFromContext(ctx)

	// Remove the key from binary-keys annotation if present
	extra := map[string]string{
		annotationBinaryKeys: updatedBinaryKeysAnnotation(obj, valueName, false),
	}
	mergedAnnotations := mergeAnnotations(obj, actor.User.Identity(), extra)

	patch := []map[string]any{
		{"op": "remove", "path": "/data/" + escapeJSONPointer(valueName)},
		{"op": "replace", "path": "/metadata/annotations", "value": mergedAnnotations},
	}

	if err := patchSecretValues(ctx, client.Namespace(teamSlug.String()), obj, patch); err != nil {
		return nil, err
	}

	err = activitylog.Create(ctx, activitylog.CreateInput{
		Action:          activityLogEntryActionRemoveSecretValue,
		Actor:           actor.User,
		EnvironmentName: new(environment),
		ResourceType:    activityLogEntryResourceTypeSecret,
		ResourceName:    secretName,
		TeamSlug:        new(teamSlug),
		Data: &SecretValueRemovedActivityLogEntryData{
			ValueName: valueName,
		},
	})
	if err != nil {
		fromContext(ctx).log.WithError(err).Errorf("unable to create activity log entry")
	}

	// Re-fetch from the K8s API to return up-to-date data without waiting for the watcher cache.
	updated, err := client.Namespace(teamSlug.String()).Get(ctx, secretName, v1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("fetching updated secret: %w", err)
	}
	return secretFromAPIResponse(updated, environment)
}

func UpdateLabels(ctx context.Context, teamSlug slug.Slug, environment, name string, labels []*model.ResourceLabel) (*Secret, error) {
	if err := model.ValidateUserLabels(labels); err != nil {
		return nil, err
	}

	w := fromContext(ctx).Watcher()
	client, err := w.SystemAuthenticatedClient(ctx, environment)
	if err != nil {
		return nil, err
	}

	// Check if the secret exists and is managed by console
	obj, err := client.Namespace(teamSlug.String()).Get(ctx, name, v1.GetOptions{})
	if err != nil {
		if k8serrors.IsNotFound(err) {
			if _, authErr := authorizeMissingSecret(ctx, PermissionUpdate, teamSlug, environment, name); authErr != nil {
				return nil, authErr
			}
		}
		return nil, err
	}
	ctx, err = authorizeLoadedSecretUpdate(ctx, teamSlug, environment, name, obj, &labels)
	if err != nil {
		return nil, err
	}

	if !secretIsManagedByConsole(obj) {
		return nil, ErrUnmanaged
	}

	existingLabels := obj.GetLabels()
	mergedLabels := model.MergeUserLabels(existingLabels, labels)

	// Nothing changed — return the current state without writing.
	if maps.Equal(mergedLabels, existingLabels) {
		return secretFromAPIResponse(obj, environment)
	}

	oldValue := model.FormatUserLabels(model.UserLabels(existingLabels))
	newValue := model.FormatUserLabels(model.UserLabels(mergedLabels))

	actor := authz.ActorFromContext(ctx)
	mergedAnnotations := mergeAnnotations(obj, actor.User.Identity(), nil)

	patch := prependResourceVersionTest(obj.GetResourceVersion(), []map[string]any{
		{"op": "replace", "path": "/metadata/labels", "value": mergedLabels},
		{"op": "replace", "path": "/metadata/annotations", "value": mergedAnnotations},
	})

	patchBytes, err := json.Marshal(patch)
	if err != nil {
		return nil, fmt.Errorf("marshaling patch: %w", err)
	}

	_, err = client.Namespace(teamSlug.String()).Patch(ctx, name, types.JSONPatchType, patchBytes, v1.PatchOptions{})
	if err != nil {
		return nil, fmt.Errorf("patching secret: %w", err)
	}

	err = activitylog.Create(ctx, activitylog.CreateInput{
		Action:          activitylog.ActivityLogEntryActionUpdated,
		Actor:           actor.User,
		EnvironmentName: new(environment),
		ResourceType:    activityLogEntryResourceTypeSecret,
		ResourceName:    name,
		TeamSlug:        new(teamSlug),
		Data: &SecretUpdatedActivityLogEntryData{
			UpdatedFields: []*SecretUpdatedActivityLogEntryDataUpdatedField{
				{
					Field:    "labels",
					OldValue: &oldValue,
					NewValue: &newValue,
				},
			},
		},
	})
	if err != nil {
		fromContext(ctx).log.WithError(err).Errorf("unable to create activity log entry")
	}

	// Re-fetch from the K8s API to return up-to-date data without waiting for the watcher cache.
	updated, err := client.Namespace(teamSlug.String()).Get(ctx, name, v1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("fetching updated secret: %w", err)
	}
	return secretFromAPIResponse(updated, environment)
}

func Delete(ctx context.Context, teamSlug slug.Slug, environment, name string) error {
	w := fromContext(ctx).Watcher()
	client, err := w.SystemAuthenticatedClient(ctx, environment)
	if err != nil {
		return err
	}

	existing, err := client.Namespace(teamSlug.String()).Get(ctx, name, v1.GetOptions{})
	if err != nil {
		if k8serrors.IsNotFound(err) {
			if _, authErr := authorizeMissingSecret(ctx, PermissionDelete, teamSlug, environment, name); authErr != nil {
				return authErr
			}
			return &watcher.ErrorNotFound{Cluster: environment, Namespace: teamSlug.String(), Name: name}
		}
		return err
	}

	delReq, err := iam.ExistingResourceCheck(PermissionDelete, teamSlug, environment, TargetKindSecret, name, existing.GetLabels(), existing.GetResourceVersion())
	if err != nil {
		return err
	}
	ctx, err = iam.CheckOrLegacy(ctx, delReq, func(context.Context) error { return nil })
	if err != nil {
		return err
	}

	var opts v1.DeleteOptions
	if rv := existing.GetResourceVersion(); iam.IsEnforcing(ctx) && rv != "" {
		opts.Preconditions = &v1.Preconditions{ResourceVersion: &rv}
	}
	// Use SystemAuthenticatedClient directly (not watcher.Delete which uses impersonation)
	if err := client.Namespace(teamSlug.String()).Delete(ctx, name, opts); err != nil {
		return err
	}

	err = activitylog.Create(ctx, activitylog.CreateInput{
		Action:          activitylog.ActivityLogEntryActionDeleted,
		Actor:           authz.ActorFromContext(ctx).User,
		EnvironmentName: new(environment),
		ResourceType:    activityLogEntryResourceTypeSecret,
		ResourceName:    name,
		TeamSlug:        new(teamSlug),
	})
	if err != nil {
		fromContext(ctx).log.WithError(err).Errorf("unable to create activity log entry")
	}

	return nil
}

func annotations(user string) map[string]string {
	m := map[string]string{
		"reloader.stakater.com/match": "true",
	}
	return kubernetes.WithCommonAnnotations(m, user)
}

func validateSecretValue(value *SecretValueInput) error {
	if len(value.Name) > validation.DNS1123SubdomainMaxLength {
		return fmt.Errorf("%q is too long: %d characters, max %d", value.Name, len(value.Name), validation.DNS1123SubdomainMaxLength)
	}

	if isEnvVarName := validation.IsEnvVarName(value.Name); len(isEnvVarName) > 0 {
		return fmt.Errorf("%q: %s", value.Name, strings.Join(isEnvVarName, ", "))
	}

	return nil
}

const annotationBinaryKeys = "nais.io/binary-keys"

// encodeValueForStorage prepares a secret value for storage in Kubernetes.
// When encoding is BASE64, the input value is already base64-encoded by the client (e.g. CLI),
// so we validate and pass it through directly (Kubernetes data field expects base64).
// When encoding is PLAIN_TEXT (or unset), we base64-encode the string value for Kubernetes storage.
func encodeValueForStorage(input *SecretValueInput) (string, error) {
	encoding := ValueEncodingPlainText
	if input.Encoding != nil {
		encoding = *input.Encoding
	}

	switch encoding {
	case ValueEncodingBase64:
		// Validate that the value is valid base64
		if _, err := base64.StdEncoding.DecodeString(input.Value); err != nil {
			return "", fmt.Errorf("value is not valid base64: %w", err)
		}
		// The value is already base64-encoded, which is what Kubernetes data field expects
		return input.Value, nil
	case ValueEncodingPlainText:
		return base64.StdEncoding.EncodeToString([]byte(input.Value)), nil
	default:
		return "", fmt.Errorf("unsupported encoding: %s", encoding)
	}
}

// getBinaryKeys parses the nais.io/binary-keys annotation from a secret.
// Returns a set of key names that are stored as binary (BASE64).
func getBinaryKeys(obj *unstructured.Unstructured) map[string]bool {
	ann := obj.GetAnnotations()
	if ann == nil {
		return nil
	}
	raw, ok := ann[annotationBinaryKeys]
	if !ok || raw == "" {
		return nil
	}
	var keys []string
	if err := json.Unmarshal([]byte(raw), &keys); err != nil {
		return nil
	}
	m := make(map[string]bool, len(keys))
	for _, k := range keys {
		m[k] = true
	}
	return m
}

// updatedBinaryKeysAnnotation returns the updated nais.io/binary-keys annotation value
// after adding or removing a key. Returns empty string if no binary keys remain.
func updatedBinaryKeysAnnotation(obj *unstructured.Unstructured, keyName string, isBinary bool) string {
	existing := getBinaryKeys(obj)
	if existing == nil {
		existing = make(map[string]bool)
	}

	if isBinary {
		existing[keyName] = true
	} else {
		delete(existing, keyName)
	}

	if len(existing) == 0 {
		return ""
	}

	keys := make([]string, 0, len(existing))
	for k := range existing {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	b, _ := json.Marshal(keys)
	return string(b)
}

// mergeAnnotations returns annotations for a JSON Patch that preserves existing annotations
// (like nais.io/binary-keys) while updating the standard ones (last-modified-at, etc.).
func mergeAnnotations(obj *unstructured.Unstructured, user string, extraAnnotations map[string]string) map[string]string {
	merged := make(map[string]string)
	// Start with existing annotations to preserve nais.io/binary-keys etc.
	maps.Copy(merged, obj.GetAnnotations())
	// Apply standard annotations (overwrites last-modified-at, etc.)
	maps.Copy(merged, annotations(user))
	// Apply extra annotations
	for k, v := range extraAnnotations {
		if v == "" {
			delete(merged, k)
		} else {
			merged[k] = v
		}
	}
	return merged
}

// decodeValueFromStorage converts raw bytes from a Kubernetes secret into a SecretValue.
// If binaryKeys is non-nil, it is used to determine encoding authoritatively.
// Otherwise falls back to utf8.Valid() heuristic for secrets not written through our API.
func decodeValueFromStorage(name string, raw []byte, binaryKeys map[string]bool) *SecretValue {
	isBinary := false
	if binaryKeys != nil {
		isBinary = binaryKeys[name]
	} else {
		// Fallback heuristic for secrets without the annotation
		isBinary = !utf8.Valid(raw)
	}

	if isBinary {
		return &SecretValue{
			Name:     name,
			Value:    base64.StdEncoding.EncodeToString(raw),
			Encoding: ValueEncodingBase64,
		}
	}

	return &SecretValue{
		Name:     name,
		Value:    string(raw),
		Encoding: ValueEncodingPlainText,
	}
}

func secretIsManagedByConsole(secret *unstructured.Unstructured) bool {
	hasConsoleLabel := kubernetes.HasManagedByConsoleLabel(secret)

	secretType, _, _ := unstructured.NestedString(secret.Object, "type")
	isOpaque := secretType == string(corev1.SecretTypeOpaque) || secretType == "kubernetes.io/Opaque"
	hasOwnerReferences := len(secret.GetOwnerReferences()) > 0
	hasFinalizers := len(secret.GetFinalizers()) > 0

	return hasConsoleLabel && isOpaque && !hasOwnerReferences && !hasFinalizers
}

// escapeJSONPointer escapes special characters in JSON Pointer (RFC 6901)
// ~ becomes ~0, / becomes ~1
func escapeJSONPointer(s string) string {
	s = strings.ReplaceAll(s, "~", "~0")
	s = strings.ReplaceAll(s, "/", "~1")
	return s
}

// ViewSecretValues returns secret values after verifying authorization and logging the access.
// This creates a temporary RBAC elevation and uses impersonation to read the values,
// providing defense in depth (API authorization + Kubernetes RBAC).
func ViewSecretValues(ctx context.Context, input ViewSecretValuesInput) (*ViewSecretValuesPayload, error) {
	// Validate reason
	if len(input.Reason) < 10 {
		return nil, apierror.Errorf("Reason must be at least 10 characters")
	}

	if !iam.IsEnforcing(ctx) {
		if err := authz.CanReadSecretValues(ctx, input.Team); err != nil {
			return nil, err
		}
	}

	actor := authz.ActorFromContext(ctx)
	loaders := fromContext(ctx)
	clusterName := environmentmapper.ClusterName(input.Environment)
	k8sClient, exists := loaders.K8sClient(clusterName)
	if !exists {
		return nil, apierror.Errorf("Environment %q does not exist.", input.Environment)
	}
	current, err := k8sClient.Resource(schema.GroupVersionResource{Version: "v1", Resource: "secrets"}).Namespace(input.Team.String()).Get(ctx, input.Name, v1.GetOptions{})
	if err != nil {
		if k8serrors.IsNotFound(err) {
			if _, authErr := authorizeMissingSecret(ctx, PermissionReadValues, input.Team, input.Environment, input.Name); authErr != nil {
				return nil, authErr
			}
		}
		return nil, fmt.Errorf("checking secret ownership: %w", err)
	}
	readReq, err := iam.ExistingResourceCheck(PermissionReadValues, input.Team, input.Environment, TargetKindSecret, input.Name, current.GetLabels(), current.GetResourceVersion())
	if err != nil {
		return nil, err
	}
	ctx, err = iam.CheckOrLegacy(ctx, readReq, func(context.Context) error { return nil })
	if err != nil {
		return nil, err
	}
	if isPostgresAccessSecret(current) {
		return nil, apierror.Errorf("PostgresAccess credentials are only available through postgresAccessConnection")
	}

	// Create temporary Role and RoleBinding for the user (1 minute TTL)
	elevationID, err := createTemporaryRBAC(ctx, loaders, input, actor)
	if err != nil {
		return nil, fmt.Errorf("creating temporary RBAC: %w", err)
	}

	// Use impersonated client to read secret values (defense in depth)
	impersonatedClient, err := loaders.Client(ctx, clusterName)
	if err != nil {
		return nil, fmt.Errorf("creating impersonated client: %w", err)
	}

	// Retry the read with backoff to allow Kubernetes RBAC to propagate.
	// The temporary Role/RoleBinding we just created may not be visible to the
	// API server immediately.
	var u *unstructured.Unstructured
	backoff := []time.Duration{100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond, 1000 * time.Millisecond}
	for attempt := range len(backoff) + 1 {
		u, err = impersonatedClient.Namespace(input.Team.String()).Get(ctx, input.Name, v1.GetOptions{})
		if err == nil {
			break
		}
		if !k8serrors.IsForbidden(err) {
			return nil, fmt.Errorf("reading secret: %w", err)
		}
		if attempt >= len(backoff) {
			return nil, fmt.Errorf("reading secret: %w", err)
		}
		select {
		case <-time.After(backoff[attempt]):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	if isPostgresAccessSecret(u) {
		return nil, apierror.Errorf("PostgresAccess credentials are only available through postgresAccessConnection")
	}

	if iam.IsEnforcing(ctx) {
		req, err := iam.ExistingResourceCheck(PermissionReadValues, input.Team, input.Environment, TargetKindSecret, input.Name, u.GetLabels(), u.GetResourceVersion())
		if err != nil {
			return nil, err
		}
		if _, err := iam.CheckOrLegacy(ctx, req, func(context.Context) error { return nil }); err != nil {
			return nil, err
		}
	}

	data, _, err := unstructured.NestedStringMap(u.Object, "data")
	if err != nil {
		return nil, err
	}

	binaryKeys := getBinaryKeys(u)

	values := make([]*SecretValue, 0, len(data))
	for k, v := range data {
		val, err := base64.StdEncoding.DecodeString(v)
		if err != nil {
			return nil, err
		}

		values = append(values, decodeValueFromStorage(k, val, binaryKeys))
	}

	slices.SortFunc(values, func(a, b *SecretValue) int {
		return strings.Compare(a.Name, b.Name)
	})

	// Log the access to activity log
	err = activitylog.Create(ctx, activitylog.CreateInput{
		Action:          activityLogEntryActionViewSecretValues,
		Actor:           actor.User,
		EnvironmentName: new(input.Environment),
		ResourceType:    activityLogEntryResourceTypeSecret,
		ResourceName:    input.Name,
		TeamSlug:        new(input.Team),
		Data: &SecretValuesViewedActivityLogEntryData{
			Reason:      input.Reason,
			ElevationID: elevationID,
		},
	})
	if err != nil {
		loaders.log.WithError(err).Errorf("unable to create activity log entry")
	}

	return &ViewSecretValuesPayload{
		Values: values,
	}, nil
}

func isPostgresAccessSecret(secret *unstructured.Unstructured) bool {
	for _, owner := range secret.GetOwnerReferences() {
		if owner.APIVersion == "nais.io/v1" && owner.Kind == "PostgresAccess" {
			return true
		}
	}
	return false
}

var (
	roleGVR        = schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "roles"}
	roleBindingGVR = schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "rolebindings"}
)

// createTemporaryRBAC creates a temporary Role and RoleBinding for reading a specific secret.
// The RBAC resources have a 1 minute TTL and will be cleaned up by euthanaisa.
func createTemporaryRBAC(ctx context.Context, loaders *loaders, input ViewSecretValuesInput, actor *authz.Actor) (string, error) {
	clusterName := environmentmapper.ClusterName(input.Environment)
	k8sClient, exists := loaders.K8sClient(clusterName)
	if !exists {
		return "", apierror.Errorf("Environment %q does not exist.", input.Environment)
	}

	elevationID := fmt.Sprintf("view-secret-%s", uuid.New().String()[:8])
	namespace := input.Team.String()
	createdAt := time.Now()
	expiresAt := createdAt.Add(1 * time.Minute) // Short TTL - just enough to read the secret

	// Create Role
	role := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "rbac.authorization.k8s.io/v1",
			"kind":       "Role",
			"metadata": map[string]any{
				"name":      elevationID,
				"namespace": namespace,
				"labels": map[string]any{
					"nais.io/elevation":             "true",
					"nais.io/elevation-type":        "SECRET",
					"euthanaisa.nais.io/kill-after": strconv.FormatInt(expiresAt.Unix(), 10),
				},
				"annotations": map[string]any{
					"nais.io/elevation-resource": input.Name,
					"nais.io/elevation-user":     actor.User.Identity(),
					"nais.io/elevation-reason":   input.Reason,
					"nais.io/elevation-created":  createdAt.Format(time.RFC3339),
				},
			},
			"rules": []any{
				map[string]any{
					"apiGroups":     []any{""},
					"resources":     []any{"secrets"},
					"verbs":         []any{"get"},
					"resourceNames": []any{input.Name},
				},
			},
		},
	}

	_, err := k8sClient.Resource(roleGVR).Namespace(namespace).Create(ctx, role, v1.CreateOptions{})
	if err != nil {
		return "", fmt.Errorf("creating role: %w", err)
	}

	// Create RoleBinding
	roleBinding := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "rbac.authorization.k8s.io/v1",
			"kind":       "RoleBinding",
			"metadata": map[string]any{
				"name":      elevationID,
				"namespace": namespace,
				"labels": map[string]any{
					"nais.io/elevation":             "true",
					"euthanaisa.nais.io/kill-after": strconv.FormatInt(expiresAt.Unix(), 10),
				},
			},
			"roleRef": map[string]any{
				"apiGroup": "rbac.authorization.k8s.io",
				"kind":     "Role",
				"name":     elevationID,
			},
			"subjects": []any{
				map[string]any{
					"apiGroup": "rbac.authorization.k8s.io",
					"kind":     "User",
					"name":     actor.User.Identity(),
				},
			},
		},
	}

	_, err = k8sClient.Resource(roleBindingGVR).Namespace(namespace).Create(ctx, roleBinding, v1.CreateOptions{})
	if err != nil {
		// Clean up the role if rolebinding creation fails
		_ = k8sClient.Resource(roleGVR).Namespace(namespace).Delete(ctx, elevationID, v1.DeleteOptions{})
		return "", fmt.Errorf("creating rolebinding: %w", err)
	}

	return elevationID, nil
}

func authorizeLoadedSecretUpdate(ctx context.Context, teamSlug slug.Slug, environment, name string, obj *unstructured.Unstructured, desiredLabels *[]*model.ResourceLabel) (context.Context, error) {
	req, err := iam.UpdateResourceCheck(PermissionUpdate, teamSlug, environment, TargetKindSecret, name, obj.GetLabels(), desiredLabels, obj.GetResourceVersion())
	if err != nil {
		return ctx, err
	}
	return iam.CheckOrLegacy(ctx, req, func(context.Context) error { return nil })
}

func authorizeMissingSecret(ctx context.Context, perm iam.Permission, teamSlug slug.Slug, environment, name string) (context.Context, error) {
	return iam.CheckExistingResourceOrLegacy(
		ctx,
		perm,
		teamSlug,
		environment,
		TargetKindSecret,
		name,
		nil,
		func() (map[string]string, string, bool, error) { return nil, "", false, nil },
		func(context.Context) error { return nil },
	)
}

func patchSecretValues(ctx context.Context, client dynamic.ResourceInterface, obj *unstructured.Unstructured, patch []map[string]any) error {
	if iam.IsEnforcing(ctx) {
		patch = prependResourceVersionTest(obj.GetResourceVersion(), patch)
	}
	patchBytes, err := json.Marshal(patch)
	if err != nil {
		return fmt.Errorf("marshaling patch: %w", err)
	}
	if _, err := client.Patch(ctx, obj.GetName(), types.JSONPatchType, patchBytes, v1.PatchOptions{}); err != nil {
		return fmt.Errorf("patching secret: %w", err)
	}
	return nil
}

func prependResourceVersionTest(rv string, ops []map[string]any) []map[string]any {
	if rv == "" {
		return ops
	}
	out := make([]map[string]any, 0, len(ops)+1)
	out = append(out, map[string]any{
		"op":    "test",
		"path":  "/metadata/resourceVersion",
		"value": rv,
	})
	out = append(out, ops...)
	return out
}
