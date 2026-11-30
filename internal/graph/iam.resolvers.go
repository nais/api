package graph

import (
	"context"
	"strings"

	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/graph/gengql"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/serviceaccount"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/user"
)

func (r *accessGrantResolver) RecipientID(ctx context.Context, obj *iam.AccessGrant) (*ident.Ident, error) {
	switch {
	case obj.UserID != nil:
		return new(user.User{UUID: *obj.UserID}.ID()), nil
	case obj.ServiceAccountID != nil:
		return new((&serviceaccount.ServiceAccount{UUID: *obj.ServiceAccountID}).ID()), nil
	default:
		return nil, nil
	}
}

func (r *mutationResolver) CreateAccessRole(ctx context.Context, input iam.CreateAccessRoleInput) (*iam.CreateAccessRolePayload, error) {
	actor, err := accessManagementActor(ctx)
	if err != nil {
		return nil, err
	}
	owner := iam.RoleOwnerTenant
	if input.TeamSlug != nil {
		owner = iam.RoleOwnerTeam
	}
	role, err := iam.CreateRole(ctx, actor, iam.CreateRoleInput{
		OwnerScope: owner, OwnerTeamSlug: input.TeamSlug, Name: input.Name,
		Description: input.Description, Permissions: accessPermissions(input.Permissions),
	})
	if err != nil {
		return nil, accessManagementError(err)
	}
	return &iam.CreateAccessRolePayload{Role: &iam.AccessRole{RoleDefinition: role}}, nil
}

func (r *mutationResolver) UpdateAccessRole(ctx context.Context, input iam.UpdateAccessRoleInput) (*iam.UpdateAccessRolePayload, error) {
	actor, err := accessManagementActor(ctx)
	if err != nil {
		return nil, err
	}
	existing, err := iam.GetAccessRole(ctx, input.RoleID)
	if err != nil {
		return nil, accessManagementError(err)
	}
	var permissions *[]iam.Permission
	if input.Permissions != nil {
		permissions = new(accessPermissions(input.Permissions))
	}
	role, err := iam.UpdateRole(ctx, actor, iam.UpdateRoleInput{
		RoleID: existing.RoleDefinition.ID, Name: input.Name, Description: input.Description, Permissions: permissions,
	})
	if err != nil {
		return nil, accessManagementError(err)
	}
	return &iam.UpdateAccessRolePayload{Role: &iam.AccessRole{RoleDefinition: role}}, nil
}

func (r *mutationResolver) DeleteAccessRole(ctx context.Context, input iam.DeleteAccessRoleInput) (*iam.DeleteAccessRolePayload, error) {
	actor, err := accessManagementActor(ctx)
	if err != nil {
		return nil, err
	}
	role, err := iam.GetAccessRole(ctx, input.RoleID)
	if err != nil {
		return nil, accessManagementError(err)
	}
	if err := iam.DeleteRole(ctx, actor, role.RoleDefinition.ID); err != nil {
		return nil, accessManagementError(err)
	}
	return &iam.DeleteAccessRolePayload{DeletedID: input.RoleID}, nil
}

func (r *mutationResolver) GrantAccessRole(ctx context.Context, input iam.GrantAccessRoleInput) (*iam.GrantAccessRolePayload, error) {
	actor, err := accessManagementActor(ctx)
	if err != nil {
		return nil, err
	}
	scope := iam.ScopeForTeam(input.TeamSlug)
	if err := iam.AuthorizeBindingRead(ctx, actor, scope, input.TeamSlug); err != nil {
		return nil, accessManagementError(err)
	}
	role, err := iam.GetAccessRole(ctx, input.RoleID)
	if err != nil {
		return nil, accessManagementError(err)
	}
	recipient, err := resolveAccessRecipient(ctx, input.RecipientID)
	if err != nil {
		return nil, err
	}
	binding, err := iam.GrantBinding(ctx, actor, iam.GrantBindingInput{
		Principal: recipient, RoleID: role.RoleDefinition.ID, ScopeType: scope, TeamSlug: input.TeamSlug,
		ConditionCEL: input.Condition, ExpiresAt: input.ExpiresAt,
	})
	if err != nil {
		return nil, accessManagementError(err)
	}
	return &iam.GrantAccessRolePayload{Grant: &iam.AccessGrant{Binding: binding}}, nil
}

func (r *mutationResolver) RenewAccessGrant(ctx context.Context, input iam.RenewAccessGrantInput) (*iam.RenewAccessGrantPayload, error) {
	actor, err := accessManagementActor(ctx)
	if err != nil {
		return nil, err
	}
	existing, err := iam.GetAccessGrant(ctx, input.GrantID)
	if err != nil {
		return nil, accessManagementError(err)
	}
	binding, err := iam.RenewBinding(ctx, actor, iam.RenewBindingInput{
		BindingID: existing.Binding.ID, ConditionCEL: input.Condition, ExpiresAt: input.ExpiresAt,
	})
	if err != nil {
		return nil, accessManagementError(err)
	}
	return &iam.RenewAccessGrantPayload{Grant: &iam.AccessGrant{Binding: binding}}, nil
}

func (r *mutationResolver) RevokeAccessGrant(ctx context.Context, input iam.RevokeAccessGrantInput) (*iam.RevokeAccessGrantPayload, error) {
	actor, err := accessManagementActor(ctx)
	if err != nil {
		return nil, err
	}
	existing, err := iam.GetAccessGrant(ctx, input.GrantID)
	if err != nil {
		return nil, accessManagementError(err)
	}
	reason := strings.TrimSpace(input.Reason)
	if reason == "" {
		return nil, apierror.Errorf("A reason is required to revoke a grant.")
	}
	binding, err := iam.RevokeBinding(ctx, actor, iam.RevokeBindingInput{BindingID: existing.Binding.ID, Reason: reason})
	if err != nil {
		return nil, accessManagementError(err)
	}
	return &iam.RevokeAccessGrantPayload{Grant: &iam.AccessGrant{Binding: binding}}, nil
}

func (r *queryResolver) ViewerAccess(ctx context.Context, checks []*iam.ViewerAccessCheckInput) ([]*iam.ViewerAccessStatus, error) {
	if len(checks) == 0 {
		return []*iam.ViewerAccessStatus{}, nil
	}
	if len(checks) > iam.MaxBatchChecks {
		return nil, apierror.Errorf("A maximum of %d access checks can be evaluated in a single request.", iam.MaxBatchChecks)
	}

	principal, err := iam.PrincipalFromContext(ctx)
	if err != nil {
		return nil, err
	}

	results := make([]*iam.ViewerAccessStatus, len(checks))
	var batchReqs []iam.CheckRequest
	var batchIndices []int

	for i, chk := range checks {
		if chk == nil {
			return nil, apierror.Errorf("Access check item at index %d must not be null.", i)
		}
		permName := strings.TrimSpace(chk.Permission)
		spec, ok := iam.LookupPermission(iam.Permission(permName))
		if !ok {
			return nil, apierror.Errorf("Unknown permission %q.", permName)
		}

		req, immediateStatus := buildPreflightCheck(ctx, spec, chk)
		if immediateStatus != nil {
			results[i] = immediateStatus
			continue
		}
		if chk.RequireDirectTeamGrant {
			if req.Team == nil {
				results[i] = &iam.ViewerAccessStatus{
					Permission: permName,
					Decision:   iam.ViewerAccessDecisionUnresolvedAttributes,
				}
				continue
			}
			req.TeamBindingOnly = true
		}

		batchReqs = append(batchReqs, req)
		batchIndices = append(batchIndices, i)
	}

	if len(batchReqs) > 0 {
		decisions, err := iam.EvaluateBatch(ctx, principal, batchReqs)
		if err != nil {
			return nil, err
		}
		for j, dec := range decisions {
			idx := batchIndices[j]
			results[idx] = iam.DecisionToViewerStatus(strings.TrimSpace(checks[idx].Permission), dec)
		}
	}

	preview := !iam.IsEnforcing(ctx)
	for _, status := range results {
		status.Preview = preview
	}
	return results, nil
}

func (r *queryResolver) AccessPermissions(ctx context.Context, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*pagination.Connection[*iam.AccessPermission], error) {
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}
	return iam.ListAccessPermissions(page), nil
}

func (r *queryResolver) AccessRoles(ctx context.Context, filter *iam.AccessRoleFilter, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*pagination.Connection[*iam.AccessRole], error) {
	actor, err := iam.PrincipalFromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}
	var teamSlug *slug.Slug
	if filter != nil {
		teamSlug = filter.TeamSlug
	}
	roles, err := iam.ListAccessRoles(ctx, actor, teamSlug, page)
	return roles, accessManagementError(err)
}

func (r *queryResolver) AccessGrants(ctx context.Context, filter *iam.AccessGrantFilter, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*pagination.Connection[*iam.AccessGrant], error) {
	actor, err := iam.PrincipalFromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}
	var teamSlug *slug.Slug
	var historical bool
	if filter != nil {
		teamSlug = filter.TeamSlug
		historical = filter.IncludeHistorical != nil && *filter.IncludeHistorical
	}
	grants, err := iam.ListAccessGrants(ctx, actor, teamSlug, historical, page)
	return grants, accessManagementError(err)
}

func (r *Resolver) AccessGrant() gengql.AccessGrantResolver { return &accessGrantResolver{r} }

type accessGrantResolver struct{ *Resolver }
