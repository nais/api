package iam

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/slug"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
)

type TeamGroupResolver func(ctx context.Context, teamSlugs []slug.Slug) ([]string, error)

type authorizedTeamsKey struct{}

func WithTeamGroupResolver(resolver TeamGroupResolver) Option {
	return func(s *contextState) {
		s.teamGroupResolver = resolver
	}
}

func WithAuthorizedTeam(ctx context.Context, teamSlug slug.Slug) context.Context {
	if teamSlug == "" {
		return ctx
	}
	existing := AuthorizedTeamsFromContext(ctx)
	if slices.Contains(existing, teamSlug) {
		return ctx
	}
	updated := append(slices.Clone(existing), teamSlug)
	return context.WithValue(ctx, authorizedTeamsKey{}, updated)
}

func AuthorizedTeamsFromContext(ctx context.Context) []slug.Slug {
	teams, _ := ctx.Value(authorizedTeamsKey{}).([]slug.Slug)
	return teams
}

func AuthorizedTeamGroups(ctx context.Context) ([]string, error) {
	teams := AuthorizedTeamsFromContext(ctx)
	if len(teams) == 0 {
		return nil, nil
	}
	st, ok := ctx.Value(stateKey).(*contextState)
	if !ok || st == nil || st.teamGroupResolver == nil {
		return nil, nil
	}
	return st.teamGroupResolver(ctx, teams)
}

type AuthorizationError struct {
	Permission Permission
	Cause      error
}

func (e *AuthorizationError) Error() string {
	return fmt.Sprintf("you are missing the %q permission to perform this action", e.Permission)
}

func (e *AuthorizationError) GraphError() string {
	return e.Error()
}

func (e *AuthorizationError) Unwrap() error {
	return e.Cause
}

func toAuthorizationError(err error, perm Permission) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrPermissionDenied) || errors.Is(err, ErrUnresolvedTarget) {
		return &AuthorizationError{
			Permission: perm,
			Cause:      err,
		}
	}
	return err
}

// Check returns a context that can impersonate the authorized team for downstream calls.
func Check(ctx context.Context, req CheckRequest) (context.Context, error) {
	if err := Authorize(ctx, req); err != nil {
		return ctx, toAuthorizationError(err, req.Permission)
	}
	if req.Team != nil {
		ctx = WithAuthorizedTeam(ctx, *req.Team)
	}
	return ctx, nil
}

// CheckScope checks a tenant or team operation without cluster resource attributes.
func CheckScope(ctx context.Context, perm Permission, teamSlug *slug.Slug, name string) error {
	req, err := ScopedTargetCheck(perm, teamSlug, name)
	if err != nil {
		return err
	}
	_, err = Check(ctx, req)
	return err
}

func CheckCoordinates(ctx context.Context, perm Permission, teamSlug slug.Slug, environment, name string, labels map[string]string) error {
	spec, ok := LookupPermission(perm)
	if !ok {
		return fmt.Errorf("%w: unknown permission %q", ErrInvalidTarget, perm)
	}
	req, err := ExistingResourceCheck(perm, teamSlug, environment, spec.TargetKind, name, labels, "")
	if err != nil {
		return err
	}
	_, err = Check(ctx, req)
	return err
}

func CheckResourceUpdate(ctx context.Context, perm Permission, teamSlug slug.Slug, environment string, kind TargetKind, name string, existingLabels map[string]string, desiredLabels []*model.ResourceLabel, resourceVersion string) (context.Context, error) {
	var desired *[]*model.ResourceLabel
	if desiredLabels != nil {
		desired = &desiredLabels
	}
	req, err := UpdateResourceCheck(perm, teamSlug, environment, kind, name, existingLabels, desired, resourceVersion)
	if err != nil {
		return ctx, err
	}
	return Check(ctx, req)
}

func GetResourceForWrite(ctx context.Context, client dynamic.ResourceInterface, perm Permission, teamSlug slug.Slug, environment string, kind TargetKind, name string, labels []*model.ResourceLabel) (*unstructured.Unstructured, error) {
	var desired *[]*model.ResourceLabel
	if labels != nil {
		desired = &labels
	}
	var obj *unstructured.Unstructured
	_, err := CheckExistingResource(ctx, perm, teamSlug, environment, kind, name, desired, func() (map[string]string, string, bool, error) {
		var err error
		obj, err = client.Get(ctx, name, metav1.GetOptions{})
		if k8serrors.IsNotFound(err) {
			return nil, "", false, nil
		}
		if err != nil {
			return nil, "", false, err
		}
		return obj.GetLabels(), obj.GetResourceVersion(), true, nil
	})
	return obj, err
}

// CheckExistingResource authorizes an operation on an existing cluster/domain
// resource using its persisted labels, while preserving Forbidden-before-NotFound
// behavior when the caller holds no candidate grant.
func CheckExistingResource(
	ctx context.Context,
	perm Permission,
	teamSlug slug.Slug,
	environment string,
	kind TargetKind,
	name string,
	desiredLabels *[]*model.ResourceLabel,
	fetchExisting func() (k8sLabels map[string]string, resourceVersion string, found bool, err error),
) (context.Context, error) {
	spec, ok := LookupPermission(perm)
	if !ok {
		return ctx, fmt.Errorf("%w: unknown permission %q", ErrInvalidTarget, perm)
	}

	k8sLabels, rv, found, err := fetchExisting()
	if err != nil {
		return ctx, err
	}

	if found {
		var req CheckRequest
		if spec.TwoStateUpdate {
			req, err = UpdateResourceCheck(perm, teamSlug, environment, kind, name, k8sLabels, desiredLabels, rv)
		} else {
			req, err = ExistingResourceCheck(perm, teamSlug, environment, kind, name, k8sLabels, rv)
		}
		if err != nil {
			return ctx, err
		}
		return Check(ctx, req)
	}

	probeReq, err := UnresolvedLabelsCheck(perm, teamSlug, environment, kind, name)
	if err != nil {
		return ctx, err
	}
	principal, err := PrincipalFromContext(ctx)
	if err != nil {
		return ctx, err
	}
	denied := &AuthorizationError{Permission: perm, Cause: ErrPermissionDenied}
	if !spec.AllowsPrincipal(principal.Kind) {
		return ctx, denied
	}
	snap, err := loadPolicySnapshot(ctx, principal, []slug.Slug{teamSlug})
	if err != nil {
		return ctx, err
	}
	matches, unresolved, err := evaluateState(ctx, probeReq, *probeReq.After, snap, evalCondition, spec)
	if len(matches) == 0 {
		if err != nil {
			return ctx, err
		}
		if !unresolved {
			return ctx, denied
		}
	}
	return ctx, apierror.ErrNotFound
}
