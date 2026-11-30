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
	RoleID       uuid.UUID
	ScopeType    ScopeType
	TeamSlug     *slug.Slug
	ConditionCEL *string
	ExpiresAt    *time.Time
	SyncExternal bool
}

type RenewBindingInput struct {
	BindingID    uuid.UUID
	ConditionCEL *string
	ExpiresAt    *time.Time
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

	existing, err := GetRole(ctx, input.RoleID)
	if err != nil {
		return nil, err
	}

	var authReq CheckRequest
	if existing.OwnerScope == RoleOwnerTenant {
		authReq = TenantTargetCheck(PermissionIAMRolesUpdate)
	} else {
		authReq, err = TeamTargetCheck(PermissionIAMRolesUpdate, *existing.OwnerTeamSlug, TargetKindRole, existing.Name)
		if err != nil {
			return nil, err
		}
	}
	if err := AuthorizePrincipal(ctx, actor, authReq); err != nil {
		return nil, err
	}

	var trimmedName *string
	if input.Name != nil {
		n := strings.TrimSpace(*input.Name)
		if n == "" || len(n) > 120 {
			return nil, fmt.Errorf("%w: role name must be 1..120 characters", ErrInvalidTarget)
		}
		if existing.OwnerScope == RoleOwnerTenant {
			if _, exists := LookupPredefinedRoleByName(n); exists {
				return nil, ErrRoleAlreadyExists
			}
		}
		trimmedName = &n
	}

	var trimmedDesc *string
	if input.Description != nil {
		d := strings.TrimSpace(*input.Description)
		trimmedDesc = &d
	}

	var normalizedPerms []Permission
	if input.Permissions != nil {
		normalizedPerms, err = validateCustomRolePermissions(existing.OwnerScope, *input.Permissions)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidTarget, err)
		}
	}

	var out *RoleDefinition
	err = database.Transaction(ctx, func(ctx context.Context) error {
		q, err := db(ctx)
		if err != nil {
			return err
		}

		updatedRow, err := q.UpdateCustomRole(ctx, iamsql.UpdateCustomRoleParams{
			ID:          input.RoleID,
			Name:        trimmedName,
			Description: trimmedDesc,
		})
		if err != nil {
			if isUniqueViolation(err) {
				return ErrRoleAlreadyExists
			}
			return err
		}

		finalPerms := existing.Permissions
		if input.Permissions != nil {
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

		auditScope := ScopeTypeForRoleOwner(existing.OwnerScope)
		if err := recordAudit(ctx, q, actor, "ROLE_UPDATED", auditScope, existing.OwnerTeamSlug, &updatedRow.ID, nil, map[string]any{
			"name":        updatedRow.Name,
			"revision":    updatedRow.Revision,
			"permissions": finalPerms,
		}); err != nil {
			return err
		}

		out = &RoleDefinition{
			ID:            updatedRow.ID,
			OwnerScope:    existing.OwnerScope,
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

	existing, err := GetRole(ctx, roleID)
	if err != nil {
		return err
	}

	var authReq CheckRequest
	if existing.OwnerScope == RoleOwnerTenant {
		authReq = TenantTargetCheck(PermissionIAMRolesDelete)
	} else {
		authReq, err = TeamTargetCheck(PermissionIAMRolesDelete, *existing.OwnerTeamSlug, TargetKindRole, existing.Name)
		if err != nil {
			return err
		}
	}
	if err := AuthorizePrincipal(ctx, actor, authReq); err != nil {
		return err
	}

	return database.Transaction(ctx, func(ctx context.Context) error {
		q, err := db(ctx)
		if err != nil {
			return err
		}
		n, err := q.DeleteCustomRole(ctx, roleID)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrRoleNotFound
		}
		return recordAudit(ctx, q, actor, "ROLE_DELETED", ScopeTypeForRoleOwner(existing.OwnerScope), existing.OwnerTeamSlug, &roleID, nil, map[string]any{
			"name": existing.Name,
		})
	})
}

func GrantBinding(ctx context.Context, actor Principal, input GrantBindingInput) (*Binding, error) {
	if !actor.Valid() || !input.Principal.Valid() || input.Principal.Kind == PrincipalSystem {
		return nil, fmt.Errorf("%w: valid grantor and recipient principals are required", ErrInvalidTarget)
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
	permissions, err := permissionsForBinding(role, input.ScopeType, input.TeamSlug)
	if err != nil {
		return nil, err
	}

	if err := validateAdministrativeBinding(role.ID, input.Principal.Kind, condPtr, input.SyncExternal); err != nil {
		return nil, err
	}
	if err := authorizeBindingManagement(ctx, actor, bindingManagementCheck{
		scope: input.ScopeType, team: input.TeamSlug, roleID: role.ID, permissions: permissions,
		self: actor.Kind == PrincipalUser && actor.UserID == input.Principal.UserID, issuing: true, expiresAt: input.ExpiresAt,
	}); err != nil {
		return nil, err
	}

	var issuerUserID *uuid.UUID
	if actor.Kind == PrincipalUser {
		u := actor.UserID
		issuerUserID = &u
	}

	var createParams iamsql.CreateBindingParams
	createParams.PrincipalKind = string(input.Principal.Kind)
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
			"recipientKind":     input.Principal.Kind,
			"recipientIdentity": input.Principal.Identity,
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

func RenewBinding(ctx context.Context, actor Principal, input RenewBindingInput) (*Binding, error) {
	if !actor.Valid() {
		return nil, fmt.Errorf("invalid actor")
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
	if existingRow.RevokedAt.Valid {
		return nil, fmt.Errorf("%w: revoked binding cannot be renewed", ErrBindingNotFound)
	}
	if BindingSource(existingRow.Source) != BindingSourceManual {
		return nil, ErrManagedBinding
	}

	scopeType := ScopeType(existingRow.ScopeType)
	teamSlug := existingRow.ScopeTeamSlug
	role, err := GetRole(ctx, existingRow.RoleID)
	if err != nil {
		return nil, err
	}

	permissions, err := permissionsForBinding(role, scopeType, teamSlug)
	if err != nil {
		return nil, err
	}
	syncExternal := existingRow.SyncExternal && condPtr == nil && input.ExpiresAt == nil
	if err := validateAdministrativeBinding(role.ID, PrincipalKind(existingRow.PrincipalKind), condPtr, syncExternal); err != nil {
		return nil, err
	}
	if err := authorizeBindingManagement(ctx, actor, bindingManagementCheck{
		scope: scopeType, team: teamSlug, roleID: role.ID, permissions: permissions,
		self:    actor.Kind == PrincipalUser && existingRow.UserID != nil && actor.UserID == *existingRow.UserID,
		issuing: true, expiresAt: input.ExpiresAt,
	}); err != nil {
		return nil, err
	}

	var issuerUserID *uuid.UUID
	if actor.Kind == PrincipalUser {
		u := actor.UserID
		issuerUserID = &u
	}

	var result *Binding
	err = database.Transaction(ctx, func(ctx context.Context) error {
		q, err := db(ctx)
		if err != nil {
			return err
		}

		updated, err := q.RenewBinding(ctx, iamsql.RenewBindingParams{
			ID:                 input.BindingID,
			ExpectedRevision:   existingRow.Revision,
			GrantedPermissions: permissions,
			ConditionCel:       condPtr,
			ExpiresAt:          toTimestamptz(input.ExpiresAt),
			SyncExternal:       syncExternal,
			IssuedByKind:       string(actor.Kind),
			IssuedByIdentity:   actor.Identity,
			IssuedByUserID:     issuerUserID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrBindingChanged
			}
			return err
		}

		if err := recordAudit(ctx, q, actor, "BINDING_RENEWED", scopeType, teamSlug, &role.ID, &updated.ID, map[string]any{
			"conditionCEL": condPtr,
			"expiresAt":    input.ExpiresAt,
			"revision":     updated.Revision,
			"permissions":  permissions,
		}); err != nil {
			return err
		}

		result = toBindingModel(updated)
		return nil
	})
	return result, err
}

func RevokeBinding(ctx context.Context, actor Principal, input RevokeBindingInput) (*Binding, error) {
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
	if existingRow.RevokedAt.Valid {
		return nil, ErrBindingNotFound
	}
	if BindingSource(existingRow.Source) != BindingSourceManual {
		return nil, ErrManagedBinding
	}

	scopeType := ScopeType(existingRow.ScopeType)
	teamSlug := existingRow.ScopeTeamSlug
	if err := authorizeBindingManagement(ctx, actor, bindingManagementCheck{
		scope: scopeType, team: teamSlug, roleID: existingRow.RoleID, permissions: existingRow.GrantedPermissions,
	}); err != nil {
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
	if err := AuthorizeBindingRead(ctx, actor, scopeType, teamSlug); err != nil {
		return nil, err
	}

	q, err := db(ctx)
	if err != nil {
		return nil, err
	}

	now := nowUTC(ctx)
	rows, err := q.ListBindingsInScope(ctx, iamsql.ListBindingsInScopeParams{
		ScopeType:         string(scopeType),
		ScopeTeamSlug:     teamSlug,
		IncludeHistorical: includeHistorical,
		EvalTime:          pgtype.Timestamptz{Time: now, Valid: true},
	})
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
	switch scopeType {
	case ScopeTenant:
		if teamSlug != nil {
			return fmt.Errorf("%w: a tenant scope cannot specify a team", ErrInvalidTarget)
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
	permission := PermissionIAMBindingsManage
	requiresDirectTeam := slices.ContainsFunc(check.permissions, func(name string) bool {
		spec, ok := LookupPermission(Permission(name))
		return ok && spec.SupportsScope(ScopeTeam) && !spec.SupportsScope(ScopeTenant)
	})
	if isAdministrativeRole(check.roleID) {
		permission = PermissionIAMGrantAdminsManage
		requiresDirectTeam = check.roleID != RoleIDTeamOwner || check.self
	}

	var teams []slug.Slug
	req := TenantTargetCheck(permission)
	switch check.scope {
	case ScopeTenant:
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
		req.TeamBindingOnly = requiresDirectTeam
	default:
		return fmt.Errorf("%w: unsupported binding scope %q", ErrInvalidTarget, check.scope)
	}

	snap, err := loadPolicySnapshot(ctx, actor, teams)
	if err != nil {
		return err
	}
	decision, err := evaluateOne(ctx, actor, req, snap)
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
