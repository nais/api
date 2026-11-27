package iam

import (
	"context"
	"errors"
	"fmt"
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

	roles := make(map[uuid.UUID]*RoleDefinition, len(snapshot.Roles)+12)
	for _, pre := range PredefinedRoles() {
		r := pre
		roles[r.ID] = &r
	}
	for k, v := range snapshot.Roles {
		roles[k] = v
	}

	snap := &loadedPolicySnapshot{
		now:      snapshot.Now.UTC(),
		bindings: snapshot.Bindings,
		roles:    roles,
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
	evalTS := pgtype.Timestamptz{Time: now, Valid: true}

	var rows []*iamsql.IamBinding
	switch principal.Kind {
	case PrincipalUser:
		uid := principal.UserID
		rows, err = q.ListApplicableBindingsForUser(ctx, iamsql.ListApplicableBindingsForUserParams{
			UserID:    &uid,
			EvalTime:  evalTS,
			TeamSlugs: teams,
		})
	case PrincipalServiceAccount:
		sid := principal.ServiceAccount
		rows, err = q.ListApplicableBindingsForServiceAccount(ctx, iamsql.ListApplicableBindingsForServiceAccountParams{
			ServiceAccountID: &sid,
			EvalTime:         evalTS,
			TeamSlugs:        teams,
		})
	case PrincipalGitHubRepository:
		rows, err = q.ListApplicableBindingsForRepository(ctx, iamsql.ListApplicableBindingsForRepositoryParams{
			EvalTime:             evalTS,
			GithubRepositoryID:   principal.RepositoryID,
			GithubRepositoryName: principal.RepositoryName,
			TeamSlugs:            teams,
		})
	default:
		return &loadedPolicySnapshot{now: now, roles: map[uuid.UUID]*RoleDefinition{}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: load bindings: %w", ErrEvaluationFailed, err)
	}

	if len(rows) == 0 {
		return &loadedPolicySnapshot{now: now, roles: map[uuid.UUID]*RoleDefinition{}}, nil
	}

	bindingIDs := make([]uuid.UUID, len(rows))
	roleIDs := make([]uuid.UUID, len(rows))
	for i, r := range rows {
		bindingIDs[i] = r.ID
		roleIDs[i] = r.RoleID
	}

	limitRows, err := q.ListLimitsForBindings(ctx, bindingIDs)
	if err != nil {
		return nil, fmt.Errorf("%w: load binding limits: %w", ErrEvaluationFailed, err)
	}
	limitsByBinding := make(map[uuid.UUID][]BindingLimit, len(rows))
	for _, lr := range limitRows {
		limitsByBinding[lr.BindingID] = append(limitsByBinding[lr.BindingID], toBindingLimitModel(lr))
	}

	roles, err := resolveRolesByIDs(ctx, q, roleIDs)
	if err != nil {
		return nil, fmt.Errorf("%w: load roles: %w", ErrEvaluationFailed, err)
	}

	bindings := make([]*Binding, len(rows))
	for i, r := range rows {
		bindings[i] = toBindingModel(r, limitsByBinding[r.ID])
	}

	return &loadedPolicySnapshot{
		now:      now,
		bindings: bindings,
		roles:    roles,
	}, nil
}

func evaluateOne(ctx context.Context, principal Principal, req CheckRequest, snap *loadedPolicySnapshot) (Decision, error) {
	spec, ok := LookupPermission(req.Permission)
	if !ok {
		return Decision{}, fmt.Errorf("%w: unknown permission %q", ErrInvalidTarget, req.Permission)
	}

	if !spec.AllowsPrincipal(principal.Kind) {
		return Decision{Allowed: false, Status: DecisionDenied}, nil
	}

	states, err := statesToEvaluate(spec, req)
	if err != nil {
		return Decision{}, err
	}

	var matchedIDs []uuid.UUID
	seenMatched := make(map[uuid.UUID]struct{})

	for _, state := range states {
		stateMatched, sawUnresolved, evalErr := evaluateState(ctx, req, spec, state, snap)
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
	spec PermissionSpec,
	state ResourceAttributes,
	snap *loadedPolicySnapshot,
) (matched []uuid.UUID, sawUnresolved bool, firstEvalErr error) {
	now := snap.now

	for _, b := range snap.bindings {
		if b.RevokedAt != nil {
			continue
		}
		if b.ExpiresAt != nil && !now.Before(*b.ExpiresAt) {
			continue
		}
		if !spec.SupportsScope(b.ScopeType) {
			continue
		}
		if !scopeMatchesTarget(b.ScopeType, b.ScopeTeamSlug, req.Team) {
			continue
		}

		role := snap.roles[b.RoleID]
		if role == nil || !roleHasPermission(role, req.Permission) {
			continue
		}

		limitOK, limitUnresolved, limitErr := evaluateDelegationLimits(ctx, req.Permission, req.Team, state, now, b.Limits)
		if limitErr != nil && firstEvalErr == nil {
			firstEvalErr = limitErr
		}
		if limitUnresolved {
			sawUnresolved = true
		}
		if !limitOK {
			continue
		}

		if b.ConditionCEL != nil && *b.ConditionCEL != "" {
			condOK, err := evalCondition(ctx, *b.ConditionCEL, state)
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

func evaluateDelegationLimits(
	ctx context.Context,
	perm Permission,
	targetTeam *slug.Slug,
	state ResourceAttributes,
	now time.Time,
	limits []BindingLimit,
) (allowed bool, sawUnresolved bool, firstEvalErr error) {
	for _, lim := range limits {
		if lim.Permission != perm {
			continue
		}
		if lim.MaxExpiresAt != nil && !now.Before(*lim.MaxExpiresAt) {
			continue
		}
		if !scopeMatchesTarget(lim.ScopeType, lim.TeamSlug, targetTeam) {
			continue
		}
		if lim.ConditionCEL != nil && *lim.ConditionCEL != "" {
			ok, err := evalCondition(ctx, *lim.ConditionCEL, state)
			if err != nil {
				if errors.Is(err, ErrUnresolvedTarget) {
					sawUnresolved = true
				} else if firstEvalErr == nil {
					firstEvalErr = err
				}
				continue
			}
			if !ok {
				continue
			}
		}
		return true, false, nil
	}
	return false, sawUnresolved, firstEvalErr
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

func roleHasPermission(role *RoleDefinition, perm Permission) bool {
	for _, rp := range role.Permissions {
		if rp.Permission == perm && (rp.AllowUse || !rp.CanDelegate) {
			return rp.AllowUse || !isDelegateOnlyEntry(rp)
		}
	}
	return false
}

func isDelegateOnlyEntry(rp RolePermissionEntry) bool {
	return !rp.AllowUse && rp.CanDelegate
}
