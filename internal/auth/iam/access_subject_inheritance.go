package iam

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"

	"github.com/google/uuid"
	"github.com/nais/api/internal/auth/iam/iamsql"
	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/slug"
)

type TeamAccessGrantInheritance string

const (
	TeamAccessGrantsOnly             TeamAccessGrantInheritance = "TEAM_ONLY"
	TeamAccessGrantsIncludeInherited TeamAccessGrantInheritance = "INCLUDE_INHERITED"
	TeamAccessGrantsInheritedOnly    TeamAccessGrantInheritance = "INHERITED_ONLY"
)

func (i TeamAccessGrantInheritance) MarshalGQL(w io.Writer) {
	_, _ = io.WriteString(w, strconv.Quote(string(i)))
}

func (i *TeamAccessGrantInheritance) UnmarshalGQL(v any) error {
	if value, ok := v.(string); ok {
		switch TeamAccessGrantInheritance(value) {
		case TeamAccessGrantsOnly, TeamAccessGrantsIncludeInherited, TeamAccessGrantsInheritedOnly:
			*i = TeamAccessGrantInheritance(value)
			return nil
		}
	}
	return fmt.Errorf("invalid team access grant inheritance: %v", v)
}

const inheritedSubjectPrefix = string(TeamAccessGrantsInheritedOnly) + ":"

func subjectScopeKey(team *slug.Slug, scope ScopeType) string {
	if team == nil {
		return string(ScopeTenant)
	}
	if scope == ScopeTenant {
		// Inherited subjects are specific to the target team, where their conditions are evaluated.
		return inheritedSubjectPrefix + team.String()
	}
	return team.String()
}

func listSubjectBindings(ctx context.Context, actor Principal, team *slug.Slug, inheritance TeamAccessGrantInheritance) ([]*Binding, error) {
	if inheritance == TeamAccessGrantsOnly {
		return ListBindings(ctx, actor, AccessScope(nil, team), team, false)
	}
	if team == nil || (inheritance != TeamAccessGrantsIncludeInherited && inheritance != TeamAccessGrantsInheritedOnly) {
		return nil, fmt.Errorf("%w: only a team view can include inherited grants", ErrInvalidTarget)
	}
	if err := AuthorizeBindingRead(ctx, actor, ScopeTeam, team); err != nil {
		return nil, err
	}
	inherited, err := inheritedTeamBindings(ctx, actor, *team)
	if err != nil || inheritance == TeamAccessGrantsInheritedOnly {
		return inherited, err
	}

	direct, err := listBindings(ctx, iamsql.ListBindingsInScopeParams{ScopeType: string(ScopeTeam), ScopeTeamSlug: team})
	if err != nil {
		return nil, err
	}
	return append(direct, inherited...), nil
}

func inheritedTeamBindings(ctx context.Context, actor Principal, team slug.Slug) ([]*Binding, error) {
	if err := AuthorizeBindingRead(ctx, actor, ScopeTenant, nil); err != nil {
		return nil, err
	}
	q, err := db(ctx)
	if err != nil {
		return nil, err
	}
	exists, err := q.AccessGrantTeamExists(ctx, team)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, apierror.ErrNotFound
	}

	bindings, err := listBindings(ctx, iamsql.ListBindingsInScopeParams{ScopeType: string(ScopeTenant)})
	if err != nil || len(bindings) == 0 {
		return bindings, err
	}
	roles, err := ListVisibleRoles(ctx, nil)
	if err != nil {
		return nil, err
	}
	permissions := make(map[uuid.UUID][]PermissionSpec)
	for _, role := range roles {
		for _, permission := range role.Permissions {
			if spec, ok := LookupPermission(permission); ok && spec.SupportsScope(ScopeTeam) {
				permissions[role.ID] = append(permissions[role.ID], spec)
			}
		}
	}

	conditions := make(map[string]bool)
	bindings = slices.DeleteFunc(bindings, func(binding *Binding) bool {
		principal := binding.PrincipalKind
		if audience := AccessGrantAudience(principal); audience == AudienceAllUsers || audience == AudienceTenantUsers {
			principal = PrincipalUser
		}
		if !slices.ContainsFunc(permissions[binding.RoleID], func(spec PermissionSpec) bool {
			return spec.AllowsPrincipal(principal) && bindingCanGrantPermission(binding, spec)
		}) {
			return true
		}
		if binding.ConditionCEL == nil || *binding.ConditionCEL == "" {
			return false
		}
		expr := *binding.ConditionCEL
		matches, found := conditions[expr]
		if !found {
			matches = conditionMayMatchTeam(ctx, expr, team)
			conditions[expr] = matches
		}
		return !matches
	})
	return bindings, ctx.Err()
}
