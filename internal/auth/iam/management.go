package iam

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/nais/api/internal/auth/iam/iamsql"
	"github.com/nais/api/internal/database"
	"github.com/nais/api/internal/slug"
)

type CreateRoleInput struct {
	OwnerScope    RoleOwnerScope
	OwnerTeamSlug *slug.Slug
	Name          string
	Description   string
	Permissions   []Permission
}

type UpdateRoleInput struct {
	RoleID      uuid.UUID
	Name        *string
	Description *string
	Permissions *[]Permission
}

type GrantBindingInput struct {
	Principal    Principal
	Audience     AccessGrantAudience
	RoleID       uuid.UUID
	ScopeType    ScopeType
	TeamSlug     *slug.Slug
	ConditionCEL *string
	ExpiresAt    *time.Time
	SyncExternal bool
}

type RevokeBindingInput struct {
	BindingID uuid.UUID
	Reason    string
}

type TeamRosterMember struct {
	UserID       uuid.UUID
	Email        string
	Name         string
	SyncExternal bool
}

func CreateRole(ctx context.Context, actor Principal, input CreateRoleInput) (*RoleDefinition, error) {
	if !actor.Valid() {
		return nil, fmt.Errorf("invalid actor")
	}

	name := strings.TrimSpace(input.Name)
	if name == "" || len(name) > 120 {
		return nil, fmt.Errorf("%w: role name must be 1..120 characters", ErrInvalidTarget)
	}

	var authReq CheckRequest
	switch input.OwnerScope {
	case RoleOwnerTenant:
		if input.OwnerTeamSlug != nil {
			return nil, fmt.Errorf("%w: tenant role must not specify owner team", ErrInvalidTarget)
		}
		if _, exists := LookupPredefinedRoleByName(name); exists {
			return nil, ErrRoleAlreadyExists
		}
		authReq = TenantTargetCheck(PermissionIAMRolesCreate)
	case RoleOwnerTeam:
		if input.OwnerTeamSlug == nil || *input.OwnerTeamSlug == "" {
			return nil, fmt.Errorf("%w: team role requires owner team slug", ErrInvalidTarget)
		}
		var err error
		authReq, err = TeamTargetCheck(PermissionIAMRolesCreate, *input.OwnerTeamSlug, TargetKindRole, name)
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("%w: invalid custom role owner scope %q", ErrInvalidTarget, input.OwnerScope)
	}

	normalizedPerms, err := validateCustomRolePermissions(input.OwnerScope, input.Permissions)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidTarget, err)
	}

	if err := AuthorizePrincipal(ctx, actor, authReq); err != nil {
		return nil, err
	}

	var out *RoleDefinition
	err = database.Transaction(ctx, func(ctx context.Context) error {
		q, err := db(ctx)
		if err != nil {
			return err
		}

		row, err := q.CreateCustomRole(ctx, iamsql.CreateCustomRoleParams{
			OwnerScope:    string(input.OwnerScope),
			OwnerTeamSlug: input.OwnerTeamSlug,
			Name:          name,
			Description:   strings.TrimSpace(input.Description),
		})
		if err != nil {
			if isUniqueViolation(err) {
				return ErrRoleAlreadyExists
			}
			return err
		}

		for _, permission := range normalizedPerms {
			if err := q.AddCustomRolePermission(ctx, iamsql.AddCustomRolePermissionParams{
				RoleID:     row.ID,
				Permission: string(permission),
			}); err != nil {
				return err
			}
		}

		auditScope := ScopeTypeForRoleOwner(input.OwnerScope)
		if err := recordAudit(ctx, q, actor, "ROLE_CREATED", auditScope, input.OwnerTeamSlug, &row.ID, nil, map[string]any{
			"name":        name,
			"permissions": normalizedPerms,
		}); err != nil {
			return err
		}

		out = &RoleDefinition{
			ID:            row.ID,
			OwnerScope:    input.OwnerScope,
			OwnerTeamSlug: input.OwnerTeamSlug,
			Name:          row.Name,
			Description:   row.Description,
			Revision:      row.Revision,
			Permissions:   normalizedPerms,
		}
		return nil
	})
	return out, err
}

func UpdateRole(ctx context.Context, actor Principal, input UpdateRoleInput) (*RoleDefinition, error) {
	if !actor.Valid() {
		return nil, fmt.Errorf("invalid actor")
	}
	if _, isPredefined := LookupPredefinedRole(input.RoleID); isPredefined {
		return nil, ErrPredefinedRole
	}

	var trimmedName *string
	if input.Name != nil {
		n := strings.TrimSpace(*input.Name)
		if n == "" || len(n) > 120 {
			return nil, fmt.Errorf("%w: role name must be 1..120 characters", ErrInvalidTarget)
		}
		trimmedName = &n
	}

	var trimmedDesc *string
	if input.Description != nil {
		d := strings.TrimSpace(*input.Description)
		trimmedDesc = &d
	}

	var out *RoleDefinition
	err := database.Transaction(ctx, func(ctx context.Context) error {
		q, err := db(ctx)
		if err != nil {
			return err
		}
		existing, err := q.LockCustomRole(ctx, input.RoleID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRoleNotFound
		}
		if err != nil {
			return err
		}
		owner := RoleOwnerScope(existing.OwnerScope)
		scope := ScopeTypeForRoleOwner(owner)
		authReq := TenantTargetCheck(PermissionIAMRolesUpdate)
		if scope == ScopeTeam {
			authReq, err = TeamTargetCheck(PermissionIAMRolesUpdate, *existing.OwnerTeamSlug, TargetKindRole, existing.Name)
			if err != nil {
				return err
			}
		}
		if err := AuthorizePrincipal(ctx, actor, authReq); err != nil {
			return err
		}
		if owner == RoleOwnerTenant && trimmedName != nil {
			if _, exists := LookupPredefinedRoleByName(*trimmedName); exists {
				return ErrRoleAlreadyExists
			}
		}

		previous, err := q.ListCustomRolePermissions(ctx, input.RoleID)
		if err != nil {
			return err
		}
		finalPerms := make([]Permission, 0, len(previous))
		for _, row := range previous {
			permission := Permission(row.Permission)
			if _, ok := LookupPermission(permission); ok {
				finalPerms = append(finalPerms, permission)
			}
		}
		if input.Permissions != nil {
			normalizedPerms, err := validateCustomRolePermissions(owner, *input.Permissions)
			if err != nil {
				return fmt.Errorf("%w: %w", ErrInvalidTarget, err)
			}
			current := make(map[Permission]bool, len(finalPerms))
			for _, permission := range finalPerms {
				current[permission] = true
			}
			var added []string
			for _, permission := range normalizedPerms {
				if !current[permission] {
					added = append(added, string(permission))
				}
			}
			if len(added) > 0 {
				if err := authorizeBindingManagement(ctx, actor, bindingManagementCheck{
					scope: scope, team: existing.OwnerTeamSlug,
					roleID: input.RoleID, permissions: added, issuing: true,
				}); err != nil {
					return err
				}
			}
			keep := make([]string, len(normalizedPerms))
			for i, permission := range normalizedPerms {
				keep[i] = string(permission)
				if err := q.AddCustomRolePermission(ctx, iamsql.AddCustomRolePermissionParams{
					RoleID:     input.RoleID,
					Permission: string(permission),
				}); err != nil {
					return err
				}
			}
			if err := q.DeleteCustomRolePermissionsExcept(ctx, iamsql.DeleteCustomRolePermissionsExceptParams{
				RoleID:          input.RoleID,
				KeepPermissions: keep,
			}); err != nil {
				return err
			}
			finalPerms = normalizedPerms
		}

		updatedRow, err := q.UpdateCustomRole(ctx, iamsql.UpdateCustomRoleParams{
			ID:          input.RoleID,
			Name:        trimmedName,
			Description: trimmedDesc,
		})
		if isUniqueViolation(err) {
			return ErrRoleAlreadyExists
		}
		if err != nil {
			return err
		}
		if err := recordAudit(ctx, q, actor, "ROLE_UPDATED", scope, existing.OwnerTeamSlug, &updatedRow.ID, nil, map[string]any{
			"name":        updatedRow.Name,
			"revision":    updatedRow.Revision,
			"permissions": finalPerms,
		}); err != nil {
			return err
		}

		out = &RoleDefinition{
			ID:            updatedRow.ID,
			OwnerScope:    owner,
			OwnerTeamSlug: existing.OwnerTeamSlug,
			Name:          updatedRow.Name,
			Description:   updatedRow.Description,
			Revision:      updatedRow.Revision,
			Permissions:   finalPerms,
		}
		return nil
	})
	return out, err
}

func DeleteRole(ctx context.Context, actor Principal, roleID uuid.UUID) error {
	if !actor.Valid() {
		return fmt.Errorf("invalid actor")
	}
	if _, isPredefined := LookupPredefinedRole(roleID); isPredefined {
		return ErrPredefinedRole
	}

	return database.Transaction(ctx, func(ctx context.Context) error {
		q, err := db(ctx)
		if err != nil {
			return err
		}
		// Lock separately so the delete guard sees grants committed while waiting for the lock.
		existing, err := q.LockCustomRole(ctx, roleID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRoleNotFound
		}
		if err != nil {
			return err
		}
		scope := ScopeTypeForRoleOwner(RoleOwnerScope(existing.OwnerScope))
		authReq := TenantTargetCheck(PermissionIAMRolesDelete)
		if scope == ScopeTeam {
			authReq, err = TeamTargetCheck(PermissionIAMRolesDelete, *existing.OwnerTeamSlug, TargetKindRole, existing.Name)
			if err != nil {
				return err
			}
		}
		if err := AuthorizePrincipal(ctx, actor, authReq); err != nil {
			return err
		}

		n, err := q.DeleteCustomRole(ctx, roleID)
		if err != nil {
			if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok &&
				pgErr.Code == "23503" && pgErr.ConstraintName == "iam_custom_roles_active_grants" {
				return ErrRoleInUse
			}
			return err
		}
		if n == 0 {
			return ErrRoleNotFound
		}
		return recordAudit(ctx, q, actor, "ROLE_DELETED", scope, existing.OwnerTeamSlug, &roleID, nil, map[string]any{
			"name": existing.Name,
		})
	})
}

func GrantBinding(ctx context.Context, actor Principal, input GrantBindingInput) (*Binding, error) {
	return grantBinding(ctx, actor, input, nil)
}

func grantBinding(ctx context.Context, actor Principal, input GrantBindingInput, policy *loadedPolicySnapshot) (*Binding, error) {
	if !actor.Valid() {
		return nil, fmt.Errorf("%w: a valid grantor is required", ErrInvalidTarget)
	}
	recipientKind, recipientIdentity := input.Principal.Kind, input.Principal.Identity
	if input.Audience != "" {
		if input.Principal != (Principal{}) {
			return nil, fmt.Errorf("%w: choose either an individual recipient or an audience", ErrInvalidTarget)
		}
		if err := input.Audience.validateScope(input.ScopeType); err != nil {
			return nil, err
		}
		recipientKind, recipientIdentity = PrincipalKind(input.Audience), input.Audience.label()
	} else if !input.Principal.Valid() || input.Principal.Kind == PrincipalSystem {
		return nil, fmt.Errorf("%w: a valid recipient is required", ErrInvalidTarget)
	}

	now := nowUTC(ctx)
	if input.ExpiresAt != nil && !now.Before(input.ExpiresAt.UTC()) {
		return nil, ErrExpiredDeadline
	}

	var condPtr *string
	if input.ConditionCEL != nil {
		trimmed := strings.TrimSpace(*input.ConditionCEL)
		if trimmed != "" {
			if err := ValidateCondition(trimmed); err != nil {
				return nil, err
			}
			condPtr = &trimmed
		}
	}

	if input.SyncExternal {
		if input.Principal.Kind != PrincipalUser || input.ScopeType != ScopeTeam || condPtr != nil || input.ExpiresAt != nil {
			return nil, fmt.Errorf("%w: scoped, expiring, or non-user bindings cannot sync externally", ErrInvalidTarget)
		}
	}

	role, err := GetRole(ctx, input.RoleID)
	if err != nil {
		return nil, err
	}
	if role.OwnerScope == RoleOwnerTeam && (input.ScopeType != ScopeTeam ||
		role.OwnerTeamSlug == nil || input.TeamSlug == nil || *role.OwnerTeamSlug != *input.TeamSlug) {
		return nil, ErrRoleNotFound
	}
	if !role.manualGrantAllowed() {
		return nil, fmt.Errorf("%w: role %q is managed by Nais", ErrManagedBinding, role.Name)
	}
	if !slices.Contains(role.grantScopes(), input.ScopeType) {
		return nil, fmt.Errorf("%w: role %q cannot be granted at %s scope", ErrRoleVisibility, role.Name, input.ScopeType)
	}
	if input.ScopeType == ScopeTenant && isPredefinedTeamRole(role.ID) && input.Principal.Kind == PrincipalGitHubRepository {
		return nil, fmt.Errorf("%w: repositories cannot receive tenant-level team roles", ErrInvalidTarget)
	}
	permissions, err := permissionsForBinding(role, input.ScopeType, input.TeamSlug)
	if err != nil {
		return nil, err
	}

	if err := validateAdministrativeBinding(role.ID, recipientKind, condPtr, input.SyncExternal); err != nil {
		return nil, err
	}
	if err := authorizeBindingManagementWithPolicy(ctx, actor, bindingManagementCheck{
		scope: input.ScopeType, team: input.TeamSlug, roleID: role.ID, permissions: permissions,
		self: actor.Kind == PrincipalUser && actor.UserID == input.Principal.UserID, issuing: true, expiresAt: input.ExpiresAt,
	}, policy); err != nil {
		return nil, err
	}

	var issuerUserID *uuid.UUID
	if actor.Kind == PrincipalUser {
		u := actor.UserID
		issuerUserID = &u
	}

	var createParams iamsql.CreateBindingParams
	createParams.PrincipalKind = string(recipientKind)
	switch input.Principal.Kind {
	case PrincipalUser:
		u := input.Principal.UserID
		createParams.UserID = &u
	case PrincipalServiceAccount:
		sa := input.Principal.ServiceAccount
		createParams.ServiceAccountID = &sa
	case PrincipalGitHubRepository:
		name := input.Principal.RepositoryName
		createParams.GithubRepositoryName = &name
		if input.Principal.RepositoryID != "" {
			id := input.Principal.RepositoryID
			createParams.GithubRepositoryID = &id
		}
	}
	createParams.RoleID = role.ID
	createParams.GrantedPermissions = permissions
	createParams.ScopeType = string(input.ScopeType)
	createParams.ScopeTeamSlug = input.TeamSlug
	createParams.ConditionCel = condPtr
	createParams.ExpiresAt = toTimestamptz(input.ExpiresAt)
	createParams.SyncExternal = input.SyncExternal
	createParams.Source = string(BindingSourceManual)
	createParams.SourceKey = ""
	createParams.IssuedByKind = string(actor.Kind)
	createParams.IssuedByIdentity = actor.Identity
	createParams.IssuedByUserID = issuerUserID

	var result *Binding
	err = database.Transaction(ctx, func(ctx context.Context) error {
		q, err := db(ctx)
		if err != nil {
			return err
		}

		created, err := q.CreateBinding(ctx, createParams)
		if err != nil {
			return err
		}

		if err := recordAudit(ctx, q, actor, "BINDING_GRANTED", input.ScopeType, input.TeamSlug, &role.ID, &created.ID, map[string]any{
			"recipientKind":     recipientKind,
			"recipientIdentity": recipientIdentity,
			"conditionCEL":      condPtr,
			"expiresAt":         input.ExpiresAt,
			"syncExternal":      input.SyncExternal,
			"permissions":       permissions,
		}); err != nil {
			return err
		}

		result = toBindingModel(created)
		return nil
	})
	return result, err
}

func updateBinding(ctx context.Context, actor Principal, binding *Binding, input DesiredGrant, policy *loadedPolicySnapshot) error {
	if !binding.editable() {
		return ErrManagedBinding
	}
	now := nowUTC(ctx)
	if input.ExpiresAt != nil && !now.Before(input.ExpiresAt.UTC()) {
		return ErrExpiredDeadline
	}

	var condPtr *string
	if input.Condition != nil {
		trimmed := strings.TrimSpace(*input.Condition)
		if trimmed != "" {
			if err := ValidateCondition(trimmed); err != nil {
				return err
			}
			condPtr = &trimmed
		}
	}

	role, err := GetRole(ctx, binding.RoleID)
	if err != nil {
		return err
	}
	if !role.manualGrantAllowed() {
		return fmt.Errorf("%w: role %q is managed by Nais", ErrManagedBinding, role.Name)
	}

	scopeType := binding.ScopeType
	teamSlug := binding.ScopeTeamSlug
	permissions := grantablePermissions(role, scopeType)
	syncExternal := binding.SyncExternal && condPtr == nil && input.ExpiresAt == nil
	if err := validateAdministrativeBinding(role.ID, binding.PrincipalKind, condPtr, syncExternal); err != nil {
		return err
	}
	if err := authorizeBindingManagementWithPolicy(ctx, actor, bindingManagementCheck{
		scope: scopeType, team: teamSlug, roleID: role.ID, permissions: permissions,
		self:    actor.Kind == PrincipalUser && binding.UserID != nil && actor.UserID == *binding.UserID,
		issuing: true, expiresAt: input.ExpiresAt,
	}, policy); err != nil {
		return err
	}

	var issuerUserID *uuid.UUID
	if actor.Kind == PrincipalUser {
		issuerUserID = &actor.UserID
	}
	q, err := db(ctx)
	if err != nil {
		return err
	}
	updated, err := q.UpdateEditableBinding(ctx, iamsql.UpdateEditableBindingParams{
		ID:                 binding.ID,
		ExpectedRevision:   binding.Revision,
		GrantedPermissions: permissions,
		ConditionCel:       condPtr,
		ExpiresAt:          toTimestamptz(input.ExpiresAt),
		SyncExternal:       syncExternal,
		IssuedByKind:       string(actor.Kind),
		IssuedByIdentity:   actor.Identity,
		IssuedByUserID:     issuerUserID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrBindingChanged
	}
	if err != nil {
		return err
	}
	return recordAudit(ctx, q, actor, "BINDING_UPDATED", scopeType, teamSlug, &role.ID, &updated.ID, map[string]any{
		"conditionCEL":   condPtr,
		"expiresAt":      input.ExpiresAt,
		"revision":       updated.Revision,
		"permissions":    permissions,
		"previousSource": binding.Source,
	})
}

func RevokeBinding(ctx context.Context, actor Principal, input RevokeBindingInput) (*Binding, error) {
	return revokeBinding(ctx, actor, input, nil)
}

func revokeBinding(ctx context.Context, actor Principal, input RevokeBindingInput, policy *loadedPolicySnapshot) (*Binding, error) {
	if !actor.Valid() {
		return nil, fmt.Errorf("invalid actor")
	}

	qOuter, err := db(ctx)
	if err != nil {
		return nil, err
	}
	existingRow, err := qOuter.GetBindingByID(ctx, input.BindingID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrBindingNotFound
		}
		return nil, err
	}
	existing := toBindingModel(existingRow)
	if existing.RevokedAt != nil {
		return nil, ErrBindingNotFound
	}
	if !existing.editable() {
		return nil, ErrManagedBinding
	}

	scopeType := ScopeType(existingRow.ScopeType)
	teamSlug := existingRow.ScopeTeamSlug
	role, err := GetRole(ctx, existingRow.RoleID)
	if err != nil {
		return nil, err
	}
	if err := authorizeBindingManagementWithPolicy(ctx, actor, bindingManagementCheck{
		scope: scopeType, team: teamSlug, roleID: existingRow.RoleID, permissions: grantablePermissions(role, scopeType),
	}, policy); err != nil {
		return nil, err
	}

	now := nowUTC(ctx)
	var reasonPtr *string
	if r := strings.TrimSpace(input.Reason); r != "" {
		reasonPtr = &r
	}

	var result *Binding
	err = database.Transaction(ctx, func(ctx context.Context) error {
		q, err := db(ctx)
		if err != nil {
			return err
		}
		revoked, err := q.RevokeBinding(ctx, iamsql.RevokeBindingParams{
			ID:                input.BindingID,
			ExpectedRevision:  &existingRow.Revision,
			RevokedAt:         pgtype.Timestamptz{Time: now, Valid: true},
			RevokedByKind:     new(string(actor.Kind)),
			RevokedByIdentity: new(actor.Identity),
			RevokeReason:      reasonPtr,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrBindingChanged
			}
			return err
		}

		if err := recordAudit(ctx, q, actor, "BINDING_REVOKED", scopeType, teamSlug, &revoked.RoleID, &revoked.ID, map[string]any{
			"reason": reasonPtr,
		}); err != nil {
			return err
		}

		result = toBindingModel(revoked)
		return nil
	})
	return result, err
}

func ListBindings(ctx context.Context, actor Principal, scopeType ScopeType, teamSlug *slug.Slug, includeHistorical bool) ([]*Binding, error) {
	if err := authorizeBindingRead(ctx, actor, scopeType, teamSlug, includeHistorical); err != nil {
		return nil, err
	}

	return listBindings(ctx, iamsql.ListBindingsInScopeParams{
		ScopeType: string(scopeType), ScopeTeamSlug: teamSlug, IncludeHistorical: includeHistorical,
	})
}

func listBindings(ctx context.Context, params iamsql.ListBindingsInScopeParams) ([]*Binding, error) {
	q, err := db(ctx)
	if err != nil {
		return nil, err
	}

	params.EvalTime = pgtype.Timestamptz{Time: nowUTC(ctx), Valid: true}
	rows, err := q.ListBindingsInScope(ctx, params)
	if err != nil {
		return nil, err
	}
	out := make([]*Binding, len(rows))
	for i, r := range rows {
		out[i] = toBindingModel(r)
	}
	return out, nil
}

func AuthorizeBindingRead(ctx context.Context, actor Principal, scopeType ScopeType, teamSlug *slug.Slug) error {
	return authorizeBindingRead(ctx, actor, scopeType, teamSlug, false)
}

func authorizeBindingRead(ctx context.Context, actor Principal, scopeType ScopeType, teamSlug *slug.Slug, includeHistorical bool) error {
	switch scopeType {
	case ScopeTenant:
		if teamSlug != nil {
			return fmt.Errorf("%w: only team scope can specify a team", ErrInvalidTarget)
		}
		return AuthorizePrincipal(ctx, actor, TenantTargetCheck(PermissionIAMBindingsRead))
	case ScopeTeam:
		if teamSlug == nil || *teamSlug == "" {
			return fmt.Errorf("%w: team slug is required", ErrInvalidTarget)
		}
		req, err := TeamTargetCheck(PermissionIAMBindingsRead, *teamSlug, TargetKindRoleBinding, teamSlug.String())
		if err != nil {
			return err
		}
		req.RequireExplicitGrant = includeHistorical
		return AuthorizePrincipal(ctx, actor, req)
	default:
		return fmt.Errorf("%w: unsupported binding scope %q", ErrInvalidTarget, scopeType)
	}
}

func ListTeamRoster(ctx context.Context, teamSlug slug.Slug) ([]TeamRosterMember, error) {
	q, err := db(ctx)
	if err != nil {
		return nil, err
	}
	now := nowUTC(ctx)
	rows, err := q.ListDistinctDirectTeamMemberUsers(ctx, iamsql.ListDistinctDirectTeamMemberUsersParams{
		TeamSlug: teamSlug,
		EvalTime: pgtype.Timestamptz{Time: now, Valid: true},
	})
	if err != nil {
		return nil, err
	}
	out := make([]TeamRosterMember, len(rows))
	for i, r := range rows {
		out[i] = TeamRosterMember{
			UserID:       r.ID,
			Email:        r.Email,
			Name:         r.Name,
			SyncExternal: r.SyncExternal,
		}
	}
	return out, nil
}

func ScopeTypeForRoleOwner(owner RoleOwnerScope) ScopeType {
	if owner == RoleOwnerTeam {
		return ScopeTeam
	}
	return ScopeTenant
}

func validateAdministrativeBinding(roleID uuid.UUID, kind PrincipalKind, condition *string, syncExternal bool) error {
	if !isAdministrativeRole(roleID) {
		return nil
	}
	if kind != PrincipalUser || condition != nil {
		return fmt.Errorf("%w: administration roles require a user and cannot have a CEL condition", ErrInvalidTarget)
	}
	if roleID == RoleIDGrantAdmin && syncExternal {
		return fmt.Errorf("%w: grant administrator bindings cannot sync externally", ErrInvalidTarget)
	}
	return nil
}

type bindingManagementCheck struct {
	scope       ScopeType
	team        *slug.Slug
	roleID      uuid.UUID
	permissions []string
	issuing     bool
	self        bool
	expiresAt   *time.Time
}

func authorizeBindingManagement(ctx context.Context, actor Principal, check bindingManagementCheck) error {
	return authorizeBindingManagementWithPolicy(ctx, actor, check, nil)
}

// AuthorizeOwnerRosterChange applies the same authority as a direct Team administration assignment.
func AuthorizeOwnerRosterChange(ctx context.Context, teamSlug slug.Slug, userID uuid.UUID, adding bool) error {
	actor, err := PrincipalFromContext(ctx)
	if err != nil {
		return err
	}
	err = authorizeBindingManagement(ctx, actor, bindingManagementCheck{
		scope: ScopeTeam, team: &teamSlug, roleID: RoleIDTeamOwner,
		self: actor.Kind == PrincipalUser && actor.UserID == userID, issuing: adding,
	})
	if errors.Is(err, ErrGrantManagementDenied) {
		return &AuthorizationError{Permission: PermissionIAMGrantAdminsManage, Cause: err}
	}
	return err
}

func authorizeBindingManagementWithPolicy(ctx context.Context, actor Principal, check bindingManagementCheck, policy *loadedPolicySnapshot) error {
	permission := PermissionIAMBindingsManage
	requiresTeamScope := slices.ContainsFunc(check.permissions, func(name string) bool {
		spec, ok := LookupPermission(Permission(name))
		return ok && spec.SupportsScope(ScopeTeam) && !spec.SupportsScope(ScopeTenant)
	})
	if isAdministrativeRole(check.roleID) {
		permission = PermissionIAMGrantAdminsManage
		requiresTeamScope = check.roleID != RoleIDTeamOwner || check.self
	}

	var teams []slug.Slug
	req := TenantTargetCheck(permission)
	switch check.scope {
	case ScopeTenant:
		if isPredefinedTeamRole(check.roleID) && check.issuing && check.self {
			return fmt.Errorf("%w: you cannot issue a tenant-level team role to yourself", ErrGrantManagementDenied)
		}
		if isPredefinedTeamRole(check.roleID) || requiresTeamScope {
			req = TenantTargetCheck(PermissionIAMGrantAdminsManage)
		}
	case ScopeTeam:
		if check.team == nil || *check.team == "" {
			return fmt.Errorf("%w: team slug is required", ErrInvalidTarget)
		}
		teams = []slug.Slug{*check.team}
		var err error
		req, err = TeamTargetCheck(permission, *check.team, TargetKindRoleBinding, check.team.String())
		if err != nil {
			return err
		}
		req.TeamBindingOnly = check.roleID == RoleIDTeamOwner && check.self
	default:
		return fmt.Errorf("%w: unsupported binding scope %q", ErrInvalidTarget, check.scope)
	}

	if policy == nil {
		var err error
		policy, err = loadPolicySnapshot(ctx, actor, teams)
		if err != nil {
			return err
		}
	}
	snap := *policy
	if check.scope == ScopeTeam && requiresTeamScope {
		snap.bindings = slices.DeleteFunc(slices.Clone(snap.bindings), func(b *Binding) bool {
			return b.ScopeType != ScopeTeam && (b.ScopeType != ScopeTenant || b.RoleID != RoleIDTeamOwner)
		})
	}
	decision, err := evaluateOne(ctx, actor, req, &snap)
	if err != nil {
		return err
	}
	if !decision.Allowed {
		return fmt.Errorf("%w: missing %s at the required scope", ErrGrantManagementDenied, permission)
	}
	if !check.issuing {
		return nil
	}
	for _, binding := range snap.bindings {
		if slices.Contains(decision.MatchedBindingIDs, binding.ID) &&
			(binding.ExpiresAt == nil || (check.expiresAt != nil && !check.expiresAt.After(*binding.ExpiresAt))) {
			return nil
		}
	}
	return fmt.Errorf("%w: requested expiry exceeds grant administrator's deadline", ErrGrantManagementDenied)
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
