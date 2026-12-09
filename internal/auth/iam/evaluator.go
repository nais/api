package iam

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/nais/api/internal/auth/iam/iamsql"
	"github.com/nais/api/internal/slug"
)

const MaxBatchChecks = 100

type DecisionStatus string

const (
	DecisionAllowed    DecisionStatus = "ALLOWED"
	DecisionDenied     DecisionStatus = "DENIED"
	DecisionUnresolved DecisionStatus = "UNRESOLVED_ATTRIBUTES"
)

type Decision struct {
	Allowed           bool
	Status            DecisionStatus
	MatchedBindingIDs []uuid.UUID
}

type PolicySnapshot struct {
	Now      time.Time
	Bindings []*Binding
	Roles    map[uuid.UUID]*RoleDefinition
	// TenantUser reports whether the evaluated user belongs to the tenant, not the external Nais organization.
	TenantUser bool
	// TeamMemberships contains the evaluated user's roster audience per team.
	TeamMemberships map[slug.Slug]AccessGrantAudience
}

type loadedPolicySnapshot struct {
	now      time.Time
	bindings []*Binding
	roles    map[uuid.UUID]*RoleDefinition
}

func EvaluateSnapshot(ctx context.Context, principal Principal, reqs []CheckRequest, snapshot PolicySnapshot) ([]Decision, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrEvaluationFailed, err)
	}
	if !principal.Valid() {
		return nil, fmt.Errorf("invalid principal")
	}
	if len(reqs) == 0 {
		return []Decision{}, nil
	}
	if len(reqs) > MaxBatchChecks {
		return nil, fmt.Errorf("%w: batch size %d exceeds maximum %d", ErrInvalidTarget, len(reqs), MaxBatchChecks)
	}

	predefined := PredefinedRoles()
	roles := make(map[uuid.UUID]*RoleDefinition, len(snapshot.Roles)+len(predefined))
	for i := range predefined {
		roles[predefined[i].ID] = &predefined[i]
	}
	maps.Copy(roles, snapshot.Roles)

	snap := &loadedPolicySnapshot{
		now: snapshot.Now.UTC(),
		bindings: slices.DeleteFunc(slices.Clone(snapshot.Bindings), func(b *Binding) bool {
			audience := AccessGrantAudience(b.PrincipalKind)
			if !audience.valid() {
				return false
			}
			if principal.Kind != PrincipalUser {
				return true
			}
			switch audience {
			case AudienceAllUsers:
				return false
			case AudienceTenantUsers:
				return !snapshot.TenantUser
			default:
				return b.ScopeTeamSlug == nil || snapshot.TeamMemberships[*b.ScopeTeamSlug] != audience
			}
		}),
		roles: roles,
	}

	out := make([]Decision, len(reqs))
	for i, req := range reqs {
		dec, err := evaluateOne(ctx, principal, req, snap)
		if err != nil {
			return nil, err
		}
		out[i] = dec
	}
	return out, nil
}

func Authorize(ctx context.Context, req CheckRequest) error {
	principal, err := PrincipalFromContext(ctx)
	if err != nil {
		return err
	}
	return AuthorizePrincipal(ctx, principal, req)
}

func AuthorizePrincipal(ctx context.Context, principal Principal, req CheckRequest) error {
	dec, err := Evaluate(ctx, principal, req)
	if err != nil {
		return err
	}
	if dec.Status == DecisionUnresolved {
		return ErrUnresolvedTarget
	}
	if !dec.Allowed {
		return fmt.Errorf("%w: missing %s", ErrPermissionDenied, req.Permission)
	}
	return nil
}

func Evaluate(ctx context.Context, principal Principal, req CheckRequest) (Decision, error) {
	decisions, err := EvaluateBatch(ctx, principal, []CheckRequest{req})
	if err != nil {
		return Decision{}, err
	}
	return decisions[0], nil
}

func EvaluateBatch(ctx context.Context, principal Principal, reqs []CheckRequest) ([]Decision, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrEvaluationFailed, err)
	}
	if !principal.Valid() {
		return nil, fmt.Errorf("invalid principal")
	}
	if len(reqs) == 0 {
		return []Decision{}, nil
	}
	if len(reqs) > MaxBatchChecks {
		return nil, fmt.Errorf("%w: batch size %d exceeds maximum %d", ErrInvalidTarget, len(reqs), MaxBatchChecks)
	}

	teamSet := make(map[slug.Slug]struct{})
	for _, r := range reqs {
		if r.Team != nil && *r.Team != "" {
			teamSet[*r.Team] = struct{}{}
		}
	}
	teams := make([]slug.Slug, 0, len(teamSet))
	for ts := range teamSet {
		teams = append(teams, ts)
	}

	snap, err := loadPolicySnapshot(ctx, principal, teams)
	if err != nil {
		return nil, err
	}

	out := make([]Decision, len(reqs))
	for i, req := range reqs {
		dec, err := evaluateOne(ctx, principal, req, snap)
		if err != nil {
			return nil, err
		}
		out[i] = dec
	}
	return out, nil
}

func IsDirectTeamMember(ctx context.Context, principal Principal, teamSlug slug.Slug) (bool, error) {
	if teamSlug == "" || !principal.Valid() {
		return false, nil
	}
	q, err := db(ctx)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrEvaluationFailed, err)
	}
	now := nowUTC(ctx)
	params := iamsql.HasActiveDirectTeamAccessParams{
		TeamSlug:      teamSlug,
		EvalTime:      pgtype.Timestamptz{Time: now, Valid: true},
		PrincipalKind: string(principal.Kind),
	}
	switch principal.Kind {
	case PrincipalUser:
		u := principal.UserID
		params.UserID = &u
	case PrincipalServiceAccount:
		sa := principal.ServiceAccount
		params.ServiceAccountID = &sa
	case PrincipalGitHubRepository:
		name := principal.RepositoryName
		params.GithubRepositoryName = &name
		if principal.RepositoryID != "" {
			id := principal.RepositoryID
			params.GithubRepositoryID = &id
		}
	default:
		return false, nil
	}

	ok, err := q.HasActiveDirectTeamAccess(ctx, params)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrEvaluationFailed, err)
	}
	return ok, nil
}

func loadPolicySnapshot(ctx context.Context, principal Principal, teams []slug.Slug) (*loadedPolicySnapshot, error) {
	q, err := db(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrEvaluationFailed, err)
	}

	now := nowUTC(ctx)
	rows, err := q.ListApplicablePolicy(ctx, iamsql.ListApplicablePolicyParams{
		PrincipalKind:        string(principal.Kind),
		UserID:               &principal.UserID,
		ServiceAccountID:     &principal.ServiceAccount,
		GithubRepositoryID:   principal.RepositoryID,
		GithubRepositoryName: principal.RepositoryName,
		EvalTime:             pgtype.Timestamptz{Time: now, Valid: true},
		TeamSlugs:            teams,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: load policy: %w", ErrEvaluationFailed, err)
	}

	snap := &loadedPolicySnapshot{now: now, roles: make(map[uuid.UUID]*RoleDefinition)}
	for _, row := range rows {
		b := toBindingModel(&row.IamBinding)
		snap.bindings = append(snap.bindings, b)
		if snap.roles[b.RoleID] != nil {
			continue
		}
		if predefined, ok := LookupPredefinedRole(b.RoleID); ok {
			snap.roles[b.RoleID] = &predefined
		} else {
			snap.roles[b.RoleID] = &RoleDefinition{ID: b.RoleID, Permissions: toPermissions(row.CustomRolePermissions)}
		}
	}

	return snap, nil
}

func evaluateOne(ctx context.Context, principal Principal, req CheckRequest, snap *loadedPolicySnapshot) (Decision, error) {
	spec, ok := LookupPermission(req.Permission)
	if !ok {
		return Decision{}, fmt.Errorf("%w: unknown permission %q", ErrInvalidTarget, req.Permission)
	}

	if !spec.AllowsPrincipal(principal.Kind) {
		return Decision{Allowed: false, Status: DecisionDenied}, nil
	}

	specs := []PermissionSpec{spec}
	if req.applyFallback != "" {
		fallback, ok := LookupPermission(req.applyFallback)
		if !ok {
			return Decision{}, fmt.Errorf("%w: unknown apply permission %q", ErrInvalidTarget, req.applyFallback)
		}
		if fallback.AllowsPrincipal(principal.Kind) {
			specs = append(specs, fallback)
		}
	}

	states, err := statesToEvaluate(spec, req)
	if err != nil {
		return Decision{}, err
	}
	if req.Permission == PermissionIAMBindingsRead && principal.Kind == PrincipalUser &&
		req.Team != nil && *req.Team != "" && !req.TeamBindingOnly && !req.RequireExplicitGrant {
		return Decision{Allowed: true, Status: DecisionAllowed}, nil
	}

	var matchedIDs []uuid.UUID
	seenMatched := make(map[uuid.UUID]struct{})

	for _, state := range states {
		stateMatched, sawUnresolved, evalErr := evaluateState(ctx, req, state, snap, evalCondition, specs...)
		if len(stateMatched) > 0 {
			for _, id := range stateMatched {
				if _, dup := seenMatched[id]; !dup {
					seenMatched[id] = struct{}{}
					matchedIDs = append(matchedIDs, id)
				}
			}
			continue
		}

		// No active grant authorized this state. Surface evaluation failures distinctly from denials.
		if evalErr != nil {
			return Decision{}, evalErr
		}
		if sawUnresolved {
			return Decision{Allowed: false, Status: DecisionUnresolved}, nil
		}
		return Decision{Allowed: false, Status: DecisionDenied}, nil
	}

	return Decision{
		Allowed:           true,
		Status:            DecisionAllowed,
		MatchedBindingIDs: matchedIDs,
	}, nil
}

func statesToEvaluate(spec PermissionSpec, req CheckRequest) ([]ResourceAttributes, error) {
	if spec.TwoStateUpdate {
		if req.Before == nil || req.After == nil {
			return nil, fmt.Errorf("%w: %s requires both existing (Before) and resulting (After) resource states", ErrInvalidTarget, spec.Permission)
		}
		return []ResourceAttributes{req.Before.Clone(), req.After.Clone()}, nil
	}

	if req.Before != nil && req.After != nil {
		return []ResourceAttributes{req.Before.Clone(), req.After.Clone()}, nil
	}
	if req.Before != nil {
		return []ResourceAttributes{req.Before.Clone()}, nil
	}
	if req.After != nil {
		return []ResourceAttributes{req.After.Clone()}, nil
	}

	var teamSlug slug.Slug
	if req.Team != nil {
		teamSlug = *req.Team
	}
	return []ResourceAttributes{{
		Team:           teamSlug,
		Kind:           spec.TargetKind,
		Labels:         map[string]string{},
		LabelsResolved: true,
	}}, nil
}

func evaluateState(
	ctx context.Context,
	req CheckRequest,
	state ResourceAttributes,
	snap *loadedPolicySnapshot,
	evaluateCondition func(context.Context, string, ResourceAttributes) (bool, error),
	specs ...PermissionSpec,
) (matched []uuid.UUID, sawUnresolved bool, firstEvalErr error) {
	targetScope := ScopeTenant
	if req.Team != nil && *req.Team != "" {
		targetScope = ScopeTeam
	}
	now := snap.now

	for _, b := range snap.bindings {
		if b.RevokedAt != nil {
			continue
		}
		if b.ExpiresAt != nil && !now.Before(*b.ExpiresAt) {
			continue
		}
		if req.TeamBindingOnly && b.ScopeType != ScopeTeam {
			continue
		}
		if !scopeMatchesTarget(b.ScopeType, b.ScopeTeamSlug, req.Team) {
			continue
		}
		if targetScope == ScopeTenant && isPredefinedTeamRole(b.RoleID) {
			continue
		}
		role := snap.roles[b.RoleID]
		if role == nil || !slices.ContainsFunc(specs, func(spec PermissionSpec) bool {
			return spec.SupportsScope(targetScope) &&
				slices.Contains(role.Permissions, spec.Permission) &&
				bindingCanGrantPermission(b, spec)
		}) {
			continue
		}
		if b.ConditionCEL != nil && *b.ConditionCEL != "" {
			condOK, err := evaluateCondition(ctx, *b.ConditionCEL, state)
			if err != nil {
				if errors.Is(err, ErrUnresolvedTarget) {
					sawUnresolved = true
				} else if firstEvalErr == nil {
					firstEvalErr = err
				}
				continue
			}
			if !condOK {
				continue
			}
		}

		matched = append(matched, b.ID)
	}

	return matched, sawUnresolved, firstEvalErr
}

func bindingCanGrantPermission(b *Binding, spec PermissionSpec) bool {
	// Legacy tenant assignments did not confer team-only permissions.
	if b.Source == BindingSourceMigrationBackfill && b.ScopeType == ScopeTenant && !spec.SupportsScope(ScopeTenant) {
		return false
	}
	return !isGrantManagementPermission(spec.Permission) || (isAdministrativeRole(b.RoleID) && b.ConditionCEL == nil)
}

func scopeMatchesTarget(bindingScope ScopeType, bindingTeam *slug.Slug, targetTeam *slug.Slug) bool {
	switch bindingScope {
	case ScopeTenant:
		return true
	case ScopeTeam:
		return targetTeam != nil && bindingTeam != nil && *bindingTeam != "" && *bindingTeam == *targetTeam
	default:
		return false
	}
}
