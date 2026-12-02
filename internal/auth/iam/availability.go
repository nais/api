package iam

import (
	"context"
	"fmt"
	"io"
	"strconv"

	"github.com/nais/api/internal/slug"
)

type AccessAvailability string

const (
	AccessAvailable   AccessAvailability = "AVAILABLE"
	AccessUnavailable AccessAvailability = "UNAVAILABLE"
	AccessNeedsInput  AccessAvailability = "NEEDS_INPUT"
)

func (a *AccessAvailability) UnmarshalGQL(v any) error {
	if value, ok := v.(string); ok {
		switch AccessAvailability(value) {
		case AccessAvailable, AccessUnavailable, AccessNeedsInput:
			*a = AccessAvailability(value)
			return nil
		}
	}
	return fmt.Errorf("%v is not a valid AccessAvailability", v)
}

func (a AccessAvailability) MarshalGQL(w io.Writer) {
	_, _ = io.WriteString(w, strconv.Quote(string(a)))
}

type CreationTarget struct {
	Environment string
	Labels      map[string]string // Nil means the form has not provided labels yet.
}

type CreationTargetResolver func(context.Context, slug.Slug) ([]CreationTarget, error)

var creationTargetResolvers = map[Permission]CreationTargetResolver{}

func RegisterCreationAvailability(perm Permission, resolve CreationTargetResolver) {
	registryMu.Lock()
	defer registryMu.Unlock()
	spec, ok := registeredPermissions[perm]
	if !ok || !spec.SupportsScope(ScopeTeam) || !spec.SupportsEnvAttr || spec.TwoStateUpdate || resolve == nil {
		panic(fmt.Sprintf("iam.RegisterCreationAvailability: invalid creation permission %q", perm))
	}
	if _, exists := creationTargetResolvers[perm]; exists {
		panic(fmt.Sprintf("iam.RegisterCreationAvailability: duplicate permission %q", perm))
	}
	creationTargetResolvers[perm] = resolve
}

func creationTargetResolver(perm Permission) CreationTargetResolver {
	registryMu.RLock()
	defer registryMu.RUnlock()
	return creationTargetResolvers[perm]
}

func SupportsCreationAvailability(perm Permission) bool {
	return creationTargetResolver(perm) != nil
}

type CreationAvailabilityCheck struct {
	Permission      Permission
	Team            slug.Slug
	TeamBindingOnly bool
}

func EvaluateCreationAvailability(ctx context.Context, principal Principal, checks []CreationAvailabilityCheck) ([]AccessAvailability, error) {
	if !principal.Valid() {
		return nil, fmt.Errorf("invalid principal")
	}
	if len(checks) == 0 {
		return nil, nil
	}
	if len(checks) > MaxBatchChecks {
		return nil, fmt.Errorf("%w: batch size exceeds %d checks", ErrInvalidTarget, MaxBatchChecks)
	}

	teams := make([]slug.Slug, len(checks))
	for i, check := range checks {
		if !SupportsCreationAvailability(check.Permission) {
			return nil, fmt.Errorf("%w: availability is not supported for %q", ErrInvalidTarget, check.Permission)
		}
		if check.Team == "" {
			return nil, fmt.Errorf("%w: availability requires a team slug", ErrInvalidTarget)
		}
		teams[i] = check.Team
	}
	snap, err := loadPolicySnapshot(ctx, principal, teams)
	if err != nil {
		return nil, err
	}

	results := make([]AccessAvailability, len(checks))
	cache := make(map[CreationAvailabilityCheck]AccessAvailability, len(checks))
	for i, check := range checks {
		if result, ok := cache[check]; ok {
			results[i] = result
			continue
		}
		result, err := evaluateCreationAvailability(ctx, principal, check, snap)
		if err != nil {
			return nil, err
		}
		cache[check] = result
		results[i] = result
	}
	return results, nil
}

func evaluateCreationAvailability(ctx context.Context, principal Principal, check CreationAvailabilityCheck, snap *loadedPolicySnapshot) (AccessAvailability, error) {
	spec, _ := LookupPermission(check.Permission)
	if !spec.AllowsPrincipal(principal.Kind) {
		return AccessUnavailable, nil
	}
	targets, err := creationTargetResolver(check.Permission)(ctx, check.Team)
	if err != nil {
		return "", err
	}
	result := AccessUnavailable
	var firstEvalErr error
	req := CheckRequest{Permission: check.Permission, Team: &check.Team, TeamBindingOnly: check.TeamBindingOnly}
	for _, target := range targets {
		state := ResourceAttributes{
			Team: check.Team, Environment: CanonicalEnvironment(target.Environment), Kind: spec.TargetKind,
			Labels: target.Labels, LabelsResolved: target.Labels != nil,
		}
		matches, unresolved, evalErr := evaluateState(ctx, req, spec, state, snap, evalPartialCreationCondition)
		if len(matches) > 0 {
			return AccessAvailable, nil
		}
		if unresolved {
			result = AccessNeedsInput
		}
		if firstEvalErr == nil {
			firstEvalErr = evalErr
		}
	}
	return result, firstEvalErr
}
