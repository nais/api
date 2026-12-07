package iam

import (
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/nais/api/internal/environmentmapper"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/slug"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

var (
	ErrInvalidTarget      = errors.New("invalid authorization target")
	ErrUnresolvedTarget   = errors.New("required target attributes are unresolved")
	ErrDisallowedResource = errors.New("resource kind is not allowed")
)

type invalidLabelTarget struct {
	err error
}

func (e invalidLabelTarget) Error() string      { return e.err.Error() }
func (e invalidLabelTarget) GraphError() string { return e.err.Error() }
func (e invalidLabelTarget) Unwrap() []error    { return []error{ErrInvalidTarget, e.err} }

type ResourceAttributes struct {
	Team           slug.Slug
	Environment    string
	Kind           TargetKind
	Name           string
	Labels         map[string]string
	LabelsResolved bool
}

func (a ResourceAttributes) Clone() ResourceAttributes {
	var cloned map[string]string
	if a.Labels != nil {
		cloned = maps.Clone(a.Labels)
	}
	return ResourceAttributes{
		Team:           a.Team,
		Environment:    a.Environment,
		Kind:           a.Kind,
		Name:           a.Name,
		Labels:         cloned,
		LabelsResolved: a.LabelsResolved,
	}
}

type CheckRequest struct {
	Permission           Permission
	Team                 *slug.Slug
	TeamBindingOnly      bool
	RequireExplicitGrant bool
	Before               *ResourceAttributes
	After                *ResourceAttributes
	ResourceVersion      string
}

func CanonicalEnvironment(envOrCluster string) string {
	trimmed := strings.TrimSpace(envOrCluster)
	if trimmed == "" {
		return ""
	}
	return environmentmapper.EnvironmentName(trimmed)
}

func VisibleLabelsFromK8s(raw map[string]string) map[string]string {
	visible := model.UserLabels(raw)
	out := make(map[string]string, len(visible))
	for _, l := range visible {
		out[l.Key] = l.Value
	}
	return out
}

func LabelsMap(visible []*model.ResourceLabel) map[string]string {
	out := make(map[string]string, len(visible))
	for _, l := range visible {
		if l == nil {
			continue
		}
		out[l.Key] = l.Value
	}
	return out
}

func VisibleLabelsFromInput(desired []*model.ResourceLabel) (map[string]string, error) {
	if err := model.ValidateUserLabels(desired); err != nil {
		return nil, invalidLabelTarget{err: err}
	}
	out := make(map[string]string, len(desired))
	for _, l := range desired {
		if l == nil {
			continue
		}
		out[l.Key] = l.Value
	}
	return out, nil
}

func TenantTargetCheck(perm Permission) CheckRequest {
	return CheckRequest{
		Permission: perm,
	}
}

func ScopedTargetCheck(perm Permission, teamSlug *slug.Slug, name string) (CheckRequest, error) {
	spec, ok := LookupPermission(perm)
	if !ok {
		return CheckRequest{}, fmt.Errorf("%w: unknown permission %q", ErrInvalidTarget, perm)
	}
	if teamSlug != nil {
		return TeamTargetCheck(perm, *teamSlug, spec.TargetKind, name)
	}
	req := TenantTargetCheck(perm)
	req.After = &ResourceAttributes{Kind: spec.TargetKind, Name: strings.TrimSpace(name), LabelsResolved: true}
	return req, nil
}

func TeamTargetCheck(perm Permission, teamSlug slug.Slug, kind TargetKind, name string) (CheckRequest, error) {
	if teamSlug == "" {
		return CheckRequest{}, fmt.Errorf("%w: team slug is required", ErrInvalidTarget)
	}
	t := teamSlug
	attrs := ResourceAttributes{
		Team:           teamSlug,
		Kind:           kind,
		Name:           strings.TrimSpace(name),
		Labels:         map[string]string{},
		LabelsResolved: true,
	}
	return CheckRequest{
		Permission: perm,
		Team:       &t,
		After:      &attrs,
	}, nil
}

func ExistingResourceCheck(perm Permission, teamSlug slug.Slug, environment string, kind TargetKind, name string, k8sLabels map[string]string, resourceVersion string) (CheckRequest, error) {
	attrs, err := buildResourceAttributes(teamSlug, environment, kind, name, VisibleLabelsFromK8s(k8sLabels), true)
	if err != nil {
		return CheckRequest{}, err
	}
	t := teamSlug
	return CheckRequest{
		Permission:      perm,
		Team:            &t,
		Before:          &attrs,
		ResourceVersion: resourceVersion,
	}, nil
}

func UnresolvedLabelsCheck(perm Permission, teamSlug slug.Slug, environment string, kind TargetKind, name string) (CheckRequest, error) {
	attrs, err := buildResourceAttributes(teamSlug, environment, kind, name, nil, false)
	if err != nil {
		return CheckRequest{}, err
	}
	t := teamSlug
	return CheckRequest{
		Permission: perm,
		Team:       &t,
		After:      &attrs,
	}, nil
}

func CreateResourceCheck(perm Permission, teamSlug slug.Slug, environment string, kind TargetKind, name string, desiredLabels []*model.ResourceLabel) (CheckRequest, error) {
	labels, err := VisibleLabelsFromInput(desiredLabels)
	if err != nil {
		return CheckRequest{}, err
	}
	attrs, err := buildResourceAttributes(teamSlug, environment, kind, name, labels, true)
	if err != nil {
		return CheckRequest{}, err
	}
	t := teamSlug
	return CheckRequest{
		Permission: perm,
		Team:       &t,
		After:      &attrs,
	}, nil
}

func UpdateResourceCheck(perm Permission, teamSlug slug.Slug, environment string, kind TargetKind, name string, existingK8sLabels map[string]string, desiredLabels *[]*model.ResourceLabel, resourceVersion string) (CheckRequest, error) {
	beforeLabels := VisibleLabelsFromK8s(existingK8sLabels)
	beforeAttrs, err := buildResourceAttributes(teamSlug, environment, kind, name, beforeLabels, true)
	if err != nil {
		return CheckRequest{}, err
	}

	var afterLabels map[string]string
	if desiredLabels == nil {
		afterLabels = maps.Clone(beforeLabels)
	} else {
		afterLabels, err = VisibleLabelsFromInput(*desiredLabels)
		if err != nil {
			return CheckRequest{}, err
		}
	}
	afterAttrs, err := buildResourceAttributes(teamSlug, environment, kind, name, afterLabels, true)
	if err != nil {
		return CheckRequest{}, err
	}

	t := teamSlug
	return CheckRequest{
		Permission:      perm,
		Team:            &t,
		Before:          &beforeAttrs,
		After:           &afterAttrs,
		ResourceVersion: resourceVersion,
	}, nil
}

// ResolveApplyCheck resolves a Kubernetes unstructured resource submitted via REST apply
// into the exact same canonical CheckRequest used by GraphQL operations. Route teamSlug
// and environment are authoritative; any manifest namespace or hidden platform labels are
// ignored for policy evaluation.
func ResolveApplyCheck(routeTeam slug.Slug, routeEnvironment string, before, desired *unstructured.Unstructured) (CheckRequest, error) {
	if routeTeam == "" {
		return CheckRequest{}, fmt.Errorf("%w: team slug is required", ErrInvalidTarget)
	}
	canonEnv := CanonicalEnvironment(routeEnvironment)
	if canonEnv == "" {
		return CheckRequest{}, fmt.Errorf("%w: environment is required", ErrInvalidTarget)
	}
	if desired == nil {
		return CheckRequest{}, fmt.Errorf("%w: desired resource is required", ErrInvalidTarget)
	}

	name := strings.TrimSpace(desired.GetName())
	if name == "" {
		return CheckRequest{}, fmt.Errorf("%w: resource must have metadata.name", ErrInvalidTarget)
	}

	pol, ok := LookupApplyPolicy(desired.GetAPIVersion(), desired.GetKind())
	if !ok {
		return CheckRequest{}, fmt.Errorf("%w: %s/%s", ErrDisallowedResource, desired.GetAPIVersion(), desired.GetKind())
	}

	afterAttrs, err := buildResourceAttributes(routeTeam, canonEnv, pol.TargetKind, name, VisibleLabelsFromK8s(desired.GetLabels()), true)
	if err != nil {
		return CheckRequest{}, err
	}

	t := routeTeam
	if before == nil {
		return CheckRequest{
			Permission: pol.CreatePermission,
			Team:       &t,
			After:      &afterAttrs,
		}, nil
	}

	beforeAttrs, err := buildResourceAttributes(routeTeam, canonEnv, pol.TargetKind, name, VisibleLabelsFromK8s(before.GetLabels()), true)
	if err != nil {
		return CheckRequest{}, err
	}

	return CheckRequest{
		Permission:      pol.UpdatePermission,
		Team:            &t,
		Before:          &beforeAttrs,
		After:           &afterAttrs,
		ResourceVersion: before.GetResourceVersion(),
	}, nil
}

func buildResourceAttributes(teamSlug slug.Slug, environment string, kind TargetKind, name string, labels map[string]string, resolved bool) (ResourceAttributes, error) {
	if teamSlug == "" {
		return ResourceAttributes{}, fmt.Errorf("%w: team slug is required", ErrInvalidTarget)
	}
	canonEnv := CanonicalEnvironment(environment)
	if canonEnv == "" {
		return ResourceAttributes{}, fmt.Errorf("%w: environment is required", ErrInvalidTarget)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return ResourceAttributes{}, fmt.Errorf("%w: resource name is required", ErrInvalidTarget)
	}
	if kind == "" {
		return ResourceAttributes{}, fmt.Errorf("%w: resource kind is required", ErrInvalidTarget)
	}
	var cloned map[string]string
	if resolved {
		cloned = make(map[string]string, len(labels))
		maps.Copy(cloned, labels)
	}
	return ResourceAttributes{
		Team:           teamSlug,
		Environment:    canonEnv,
		Kind:           kind,
		Name:           name,
		Labels:         cloned,
		LabelsResolved: resolved,
	}, nil
}
