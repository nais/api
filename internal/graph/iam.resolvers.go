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
	"github.com/nais/api/internal/team"
	"github.com/nais/api/internal/user"
)

func (r *accessGrantResolver) RecipientID(ctx context.Context, obj *iam.AccessGrant) (*ident.Ident, error) {
	return accessGrantRecipientID(obj), nil
}

func (r *accessGrantSubjectResolver) Recipient(ctx context.Context, obj *iam.AccessGrantSubject) (iam.AccessGrantRecipient, error) {
	grant := obj.RepresentativeGrant()
	switch {
	case grant.UserID != nil:
		return user.Get(ctx, *grant.UserID)
	case grant.ServiceAccountID != nil:
		return serviceaccount.Get(ctx, *grant.ServiceAccountID)
	default:
		return nil, nil
	}
}

func (r *mutationResolver) CreateAccessRole(ctx context.Context, input iam.CreateAccessRoleInput) (*iam.CreateAccessRolePayload, error) {
	actor, err := iam.PrincipalFromContext(ctx)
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
	actor, err := iam.PrincipalFromContext(ctx)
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
	actor, err := iam.PrincipalFromContext(ctx)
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

func (r *mutationResolver) SetAccessGrants(ctx context.Context, input iam.SetAccessGrantsInput) (*iam.SetAccessGrantsPayload, error) {
	actor, err := iam.PrincipalFromContext(ctx)
	if err != nil {
		return nil, err
	}
	scope := iam.AccessScope(nil, input.TeamSlug)
	if err := iam.AuthorizeBindingRead(ctx, actor, scope, input.TeamSlug); err != nil {
		return nil, accessManagementError(err)
	}
	if (input.RecipientID == nil) == (input.Audience == nil) {
		return nil, apierror.Errorf("Choose exactly one of recipientID or audience.")
	}
	grantScope := iam.RecipientGrantScope{Scope: scope, Team: input.TeamSlug}
	var recipient iam.AccessGrantRecipient
	if input.Audience != nil {
		grantScope.Audience = *input.Audience
	} else {
		recipient, grantScope.Principal, err = resolveAccessRecipient(ctx, *input.RecipientID, input.TeamSlug)
		if err != nil {
			return nil, err
		}
	}
	grants := make([]iam.DesiredGrant, 0, len(input.Grants))
	for _, selection := range input.Grants {
		if selection == nil {
			return nil, apierror.Errorf("Access grant selections must not be null.")
		}
		grant, err := selection.DesiredGrant()
		if err != nil {
			return nil, accessManagementError(err)
		}
		grants = append(grants, grant)
	}
	var reason string
	if input.RevokeReason != nil {
		reason = *input.RevokeReason
	}
	result, err := iam.SetRecipientGrants(ctx, actor, grantScope, input.ExpectedRevision, reason, grants)
	if err != nil {
		return nil, accessManagementError(err)
	}
	return &iam.SetAccessGrantsPayload{Recipient: recipient, Audience: input.Audience, Result: result}, nil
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
	var availabilityChecks []iam.CreationAvailabilityCheck
	var availabilityIndices []int

	for i, chk := range checks {
		if chk == nil {
			return nil, apierror.Errorf("Access check item at index %d must not be null.", i)
		}
		permName := strings.TrimSpace(chk.Permission)
		spec, ok := iam.LookupPermission(iam.Permission(permName))
		if !ok {
			return nil, apierror.Errorf("Unknown permission %q.", permName)
		}
		if chk.CheckAvailability {
			if !iam.SupportsCreationAvailability(spec.Permission) {
				return nil, apierror.Errorf("Availability checks are not supported for %q.", permName)
			}
			check := iam.CreationAvailabilityCheck{
				Permission: spec.Permission, TeamBindingOnly: chk.RequireDirectTeamGrant,
			}
			if chk.TeamSlug != nil {
				check.Team = *chk.TeamSlug
			}
			if check.Team == "" && check.RequiresTeam(spec) {
				return nil, apierror.Errorf("Availability checks require a team slug.")
			}
			if chk.TargetID != nil || chk.EnvironmentName != nil || chk.ResourceName != nil || chk.ProposedLabels != nil {
				return nil, apierror.Errorf("Availability checks do not accept a target ID, environment, name, or labels.")
			}
			availabilityChecks = append(availabilityChecks, check)
			availabilityIndices = append(availabilityIndices, i)
			continue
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

	if len(availabilityChecks) > 0 {
		availability, err := iam.EvaluateCreationAvailability(ctx, principal, availabilityChecks)
		if err != nil {
			return nil, err
		}
		for i, status := range availability {
			results[availabilityIndices[i]] = &iam.ViewerAccessStatus{
				Permission:   string(availabilityChecks[i].Permission),
				Decision:     iam.ViewerAccessDecisionUnresolvedAttributes,
				Availability: &status,
			}
		}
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
	roles, err := iam.ListAccessRoles(ctx, actor, filter, page)
	return roles, accessManagementError(err)
}

func (r *queryResolver) AccessGrants(ctx context.Context, filter *iam.AccessGrantFilter, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*iam.AccessGrantConnection, error) {
	actor, err := iam.PrincipalFromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}
	grants, err := iam.ListAccessGrants(ctx, actor, filter, page)
	return grants, accessManagementError(err)
}

func (r *queryResolver) AccessGrantSubjects(ctx context.Context, filter *iam.AccessGrantSubjectFilter, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*iam.AccessGrantSubjectConnection, error) {
	return accessGrantSubjects(ctx, nil, iam.TeamAccessGrantsOnly, filter, first, after, last, before)
}

func (r *serviceAccountResolver) AccessGrants(ctx context.Context, obj *serviceaccount.ServiceAccount, filter *iam.ServiceAccountAccessGrantsFilter, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*iam.AccessGrantConnection, error) {
	var team *slug.Slug
	if filter != nil {
		team = filter.TeamSlug
	}
	return recipientAccessGrants(ctx, iam.ServiceAccountPrincipal(obj.UUID, obj.Name), team, first, after, last, before)
}

func (r *teamResolver) AccessGrantSubjects(ctx context.Context, obj *team.Team, filter *iam.AccessGrantSubjectFilter, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor, inheritance *iam.TeamAccessGrantInheritance) (*iam.AccessGrantSubjectConnection, error) {
	mode := iam.TeamAccessGrantsOnly
	if inheritance != nil {
		mode = *inheritance
	}
	return accessGrantSubjects(ctx, &obj.Slug, mode, filter, first, after, last, before)
}

func (r *userResolver) AccessGrants(ctx context.Context, obj *user.User, filter *iam.UserAccessGrantsFilter, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*iam.AccessGrantConnection, error) {
	var team *slug.Slug
	if filter != nil {
		team = filter.TeamSlug
	}
	return recipientAccessGrants(ctx, iam.UserPrincipal(obj.UUID, obj.Email), team, first, after, last, before)
}

func (r *Resolver) AccessGrant() gengql.AccessGrantResolver { return &accessGrantResolver{r} }

func (r *Resolver) AccessGrantSubject() gengql.AccessGrantSubjectResolver {
	return &accessGrantSubjectResolver{r}
}

type (
	accessGrantResolver        struct{ *Resolver }
	accessGrantSubjectResolver struct{ *Resolver }
)
