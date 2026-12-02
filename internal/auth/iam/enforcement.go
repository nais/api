package iam

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/slug"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type EnforcementMode string

const (
	ModeShadow  EnforcementMode = "SHADOW"
	ModeEnforce EnforcementMode = "ENFORCE"
)

type ShadowDivergence string

const (
	DivergenceNone            ShadowDivergence = ""
	DivergenceOldAllowNewDeny ShadowDivergence = "OLD_ALLOW_NEW_DENY"
	DivergenceOldDenyNewAllow ShadowDivergence = "OLD_DENY_NEW_ALLOW"
	DivergenceNewEvalError    ShadowDivergence = "NEW_EVAL_ERROR"
)

type ShadowComparison struct {
	Permission    Permission
	PrincipalKind PrincipalKind
	PrincipalID   string
	Team          *slug.Slug
	LegacyAllowed bool
	NewDecision   Decision
	NewError      error
	Divergence    ShadowDivergence
}

type ShadowObserver func(ctx context.Context, cmp ShadowComparison)

type TeamGroupResolver func(ctx context.Context, teamSlugs []slug.Slug) ([]string, error)

type authorizedTeamsKey struct{}

func WithEnforcementMode(mode EnforcementMode) Option {
	return func(s *contextState) {
		if mode == ModeEnforce || mode == ModeShadow {
			s.mode = mode
		}
	}
}

func WithShadowObserver(obs ShadowObserver) Option {
	return func(s *contextState) {
		s.shadowObserver = obs
	}
}

func WithTeamGroupResolver(resolver TeamGroupResolver) Option {
	return func(s *contextState) {
		s.teamGroupResolver = resolver
	}
}

func ModeFromEnv() EnforcementMode {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("AUTHZ_ENFORCEMENT_MODE")), string(ModeEnforce)) {
		return ModeEnforce
	}
	return ModeShadow
}

func ModeFromContext(ctx context.Context) EnforcementMode {
	if st, ok := ctx.Value(stateKey).(*contextState); ok && st != nil && st.mode != "" {
		return st.mode
	}
	return ModeShadow
}

func IsEnforcing(ctx context.Context) bool {
	return ModeFromContext(ctx) == ModeEnforce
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
	if errors.Is(err, ErrPermissionDenied) {
		return &AuthorizationError{
			Permission: perm,
			Cause:      err,
		}
	}
	return err
}

// CheckOrLegacy enforces the new IAM model when ModeEnforce is active (with no legacy
// fallback on denial or error). When ModeShadow is active, it enforces legacyFn while
// comparing the new evaluator decision on the exact same CheckRequest without executing
// downstream mutations twice.
func CheckOrLegacy(ctx context.Context, req CheckRequest, legacyFn func(context.Context) error) (context.Context, error) {
	mode := ModeFromContext(ctx)
	if mode == ModeEnforce {
		if err := Authorize(ctx, req); err != nil {
			return ctx, toAuthorizationError(err, req.Permission)
		}
		if req.Team != nil {
			ctx = WithAuthorizedTeam(ctx, *req.Team)
		}
		return ctx, nil
	}

	legacyErr := legacyFn(ctx)

	if HasContext(ctx) {
		if principal, pErr := PrincipalFromContext(ctx); pErr == nil {
			dec, evalErr := Evaluate(ctx, principal, req)
			recordShadowComparison(ctx, req, principal, legacyErr == nil, dec, evalErr)
		}
	}

	return ctx, legacyErr
}

// CheckExistingResourceOrLegacy authorizes an operation on an existing cluster/domain
// resource using its persisted labels, while preserving Forbidden-before-NotFound
// behavior when the caller holds no candidate grant in ModeEnforce.
func CheckExistingResourceOrLegacy(
	ctx context.Context,
	perm Permission,
	teamSlug slug.Slug,
	environment string,
	kind TargetKind,
	name string,
	desiredLabels *[]*model.ResourceLabel,
	fetchExisting func() (k8sLabels map[string]string, resourceVersion string, found bool, err error),
	legacyFn func(context.Context) error,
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
		return CheckOrLegacy(ctx, req, legacyFn)
	}

	if !IsEnforcing(ctx) {
		return ctx, legacyFn(ctx)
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
	matches, unresolved, err := evaluateState(ctx, probeReq, spec, *probeReq.After, snap, evalCondition)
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

var (
	shadowMetricOnce    sync.Once
	shadowCompareMetric metric.Int64Counter
)

func getShadowCounter() metric.Int64Counter {
	shadowMetricOnce.Do(func() {
		shadowCompareMetric, _ = otel.Meter("nais_iam").Int64Counter(
			"nais_iam_shadow_comparisons_total",
			metric.WithDescription("Total shadow comparisons between legacy and IAM authorization decisions"),
		)
	})
	return shadowCompareMetric
}

func recordShadowComparison(ctx context.Context, req CheckRequest, principal Principal, legacyAllowed bool, dec Decision, evalErr error) {
	var div ShadowDivergence
	divLabel := "NONE"
	switch {
	case evalErr != nil:
		div = DivergenceNewEvalError
		divLabel = string(div)
	case legacyAllowed && !dec.Allowed:
		div = DivergenceOldAllowNewDeny
		divLabel = string(div)
	case !legacyAllowed && dec.Allowed:
		div = DivergenceOldDenyNewAllow
		divLabel = string(div)
	}

	if counter := getShadowCounter(); counter != nil {
		counter.Add(ctx, 1, metric.WithAttributes(
			attribute.String("permission", string(req.Permission)),
			attribute.String("principal_kind", string(principal.Kind)),
			attribute.String("divergence", divLabel),
		))
	}

	st, ok := ctx.Value(stateKey).(*contextState)
	if !ok || st == nil || st.shadowObserver == nil {
		return
	}

	st.shadowObserver(ctx, ShadowComparison{
		Permission:    req.Permission,
		PrincipalKind: principal.Kind,
		PrincipalID:   principal.Identity,
		Team:          req.Team,
		LegacyAllowed: legacyAllowed,
		NewDecision:   dec,
		NewError:      evalErr,
		Divergence:    div,
	})
}
