package iam

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	celast "github.com/google/cel-go/common/ast"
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
	Permissions   []RolePermissionEntry
}

type UpdateRoleInput struct {
	RoleID      uuid.UUID
	Name        *string
	Description *string
	Permissions *[]RolePermissionEntry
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

	// Ensure creator has delegation authority over any delegatable permissions included in the role.
	for _, rp := range normalizedPerms {
		if rp.CanDelegate {
			if err := ensureActorHasPermissionScope(ctx, actor, rp.Permission, ScopeTypeForRoleOwner(input.OwnerScope), input.OwnerTeamSlug); err != nil {
				return nil, err
			}
		}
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

		for _, rp := range normalizedPerms {
			if err := q.UpsertCustomRolePermission(ctx, iamsql.UpsertCustomRolePermissionParams{
				RoleID:      row.ID,
				Permission:  string(rp.Permission),
				CanDelegate: rp.CanDelegate,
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

	var normalizedPerms []RolePermissionEntry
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
			for i, rp := range normalizedPerms {
				keep[i] = string(rp.Permission)
				if err := q.UpsertCustomRolePermission(ctx, iamsql.UpsertCustomRolePermissionParams{
					RoleID:      input.RoleID,
					Permission:  string(rp.Permission),
					CanDelegate: rp.CanDelegate,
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
	if err := ValidateRoleScopeBinding(role, input.ScopeType, input.TeamSlug); err != nil {
		return nil, err
	}

	if err := authorizeBindingGrantManagement(ctx, actor, input.ScopeType, input.TeamSlug, condPtr); err != nil {
		return nil, err
	}

	isSelf := samePrincipal(actor, input.Principal)
	plannedLimits, err := computeDelegationLimits(ctx, actor, isSelf, role, input.ScopeType, input.TeamSlug, condPtr, input.ExpiresAt, now)
	if err != nil {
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

		limits := make([]BindingLimit, 0, len(plannedLimits))
		for _, pl := range plannedLimits {
			lr, err := q.InsertBindingLimit(ctx, iamsql.InsertBindingLimitParams{
				BindingID:         created.ID,
				Permission:        string(pl.Permission),
				CanDelegate:       pl.CanDelegate,
				SourceBindingID:   pl.SourceBindingID,
				LimitScopeType:    string(pl.ScopeType),
				LimitTeamSlug:     pl.TeamSlug,
				LimitConditionCel: pl.ConditionCEL,
				MaxExpiresAt:      toTimestamptz(pl.MaxExpiresAt),
			})
			if err != nil {
				return err
			}
			limits = append(limits, toBindingLimitModel(lr))
		}

		if err := recordAudit(ctx, q, actor, "BINDING_GRANTED", input.ScopeType, input.TeamSlug, &role.ID, &created.ID, map[string]any{
			"recipientKind":     input.Principal.Kind,
			"recipientIdentity": input.Principal.Identity,
			"conditionCEL":      condPtr,
			"expiresAt":         input.ExpiresAt,
			"syncExternal":      input.SyncExternal,
		}); err != nil {
			return err
		}

		result = toBindingModel(created, limits)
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

	scopeType := ScopeType(existingRow.ScopeType)
	teamSlug := existingRow.ScopeTeamSlug
	if err := authorizeBindingGrantManagement(ctx, actor, scopeType, teamSlug, condPtr); err != nil {
		return nil, err
	}

	role, err := GetRole(ctx, existingRow.RoleID)
	if err != nil {
		return nil, err
	}

	isSelf := samePrincipalAsRow(actor, existingRow)
	plannedLimits, err := computeDelegationLimits(ctx, actor, isSelf, role, scopeType, teamSlug, condPtr, input.ExpiresAt, now)
	if err != nil {
		return nil, err
	}

	syncExternal := existingRow.SyncExternal && condPtr == nil && input.ExpiresAt == nil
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

		updated, err := q.UpdateBindingConditionAndExpiry(ctx, iamsql.UpdateBindingConditionAndExpiryParams{
			ID:               input.BindingID,
			ConditionCel:     condPtr,
			ExpiresAt:        toTimestamptz(input.ExpiresAt),
			SyncExternal:     syncExternal,
			IssuedByKind:     string(actor.Kind),
			IssuedByIdentity: actor.Identity,
			IssuedByUserID:   issuerUserID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrBindingNotFound
			}
			return err
		}

		if err := q.DeleteBindingLimits(ctx, updated.ID); err != nil {
			return err
		}

		limits := make([]BindingLimit, 0, len(plannedLimits))
		for _, pl := range plannedLimits {
			lr, err := q.InsertBindingLimit(ctx, iamsql.InsertBindingLimitParams{
				BindingID:         updated.ID,
				Permission:        string(pl.Permission),
				CanDelegate:       pl.CanDelegate,
				SourceBindingID:   pl.SourceBindingID,
				LimitScopeType:    string(pl.ScopeType),
				LimitTeamSlug:     pl.TeamSlug,
				LimitConditionCel: pl.ConditionCEL,
				MaxExpiresAt:      toTimestamptz(pl.MaxExpiresAt),
			})
			if err != nil {
				return err
			}
			limits = append(limits, toBindingLimitModel(lr))
		}

		if err := recordAudit(ctx, q, actor, "BINDING_RENEWED", scopeType, teamSlug, &role.ID, &updated.ID, map[string]any{
			"conditionCEL": condPtr,
			"expiresAt":    input.ExpiresAt,
			"revision":     updated.Revision,
		}); err != nil {
			return err
		}

		result = toBindingModel(updated, limits)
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

	scopeType := ScopeType(existingRow.ScopeType)
	teamSlug := existingRow.ScopeTeamSlug
	if err := authorizeBindingRevocation(ctx, actor, existingRow); err != nil {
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
			RevokedAt:         pgtype.Timestamptz{Time: now, Valid: true},
			RevokedByKind:     new(string(actor.Kind)),
			RevokedByIdentity: new(actor.Identity),
			RevokeReason:      reasonPtr,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrBindingNotFound
			}
			return err
		}

		if err := recordAudit(ctx, q, actor, "BINDING_REVOKED", scopeType, teamSlug, &revoked.RoleID, &revoked.ID, map[string]any{
			"reason": reasonPtr,
		}); err != nil {
			return err
		}

		result = toBindingModel(revoked, nil)
		return nil
	})
	return result, err
}

func ListBindings(ctx context.Context, actor Principal, scopeType ScopeType, teamSlug *slug.Slug, includeHistorical bool) ([]*Binding, error) {
	var authReq CheckRequest
	if scopeType == ScopeTenant {
		authReq = TenantTargetCheck(PermissionIAMBindingsRead)
	} else {
		if teamSlug == nil || *teamSlug == "" {
			return nil, fmt.Errorf("%w: team slug is required", ErrInvalidTarget)
		}
		var err error
		authReq, err = TeamTargetCheck(PermissionIAMBindingsRead, *teamSlug, TargetKindRoleBinding, teamSlug.String())
		if err != nil {
			return nil, err
		}
	}
	if err := AuthorizePrincipal(ctx, actor, authReq); err != nil {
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
	if len(rows) == 0 {
		return []*Binding{}, nil
	}

	ids := make([]uuid.UUID, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	limitRows, err := q.ListLimitsForBindings(ctx, ids)
	if err != nil {
		return nil, err
	}
	limitsByID := make(map[uuid.UUID][]BindingLimit, len(rows))
	for _, lr := range limitRows {
		limitsByID[lr.BindingID] = append(limitsByID[lr.BindingID], toBindingLimitModel(lr))
	}

	out := make([]*Binding, len(rows))
	for i, r := range rows {
		out[i] = toBindingModel(r, limitsByID[r.ID])
	}
	return out, nil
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

func authorizeBindingGrantManagement(ctx context.Context, actor Principal, scopeType ScopeType, teamSlug *slug.Slug, _ *string) error {
	if err := authorizeUnconditionalBindingManagement(ctx, actor, scopeType, teamSlug); err == nil {
		return nil
	} else if !errors.Is(err, ErrPermissionDenied) {
		return err
	}

	if hasConditionalBindingManage(ctx, actor, scopeType, teamSlug, func(string) bool { return true }) {
		return nil
	}
	return fmt.Errorf("%w: missing %s", ErrPermissionDenied, PermissionIAMBindingsManage)
}

func authorizeBindingRevocation(ctx context.Context, actor Principal, target *iamsql.IamBinding) error {
	scopeType := ScopeType(target.ScopeType)
	teamSlug := target.ScopeTeamSlug

	if err := authorizeUnconditionalBindingManagement(ctx, actor, scopeType, teamSlug); err == nil {
		return nil
	} else if !errors.Is(err, ErrPermissionDenied) {
		return err
	}

	if target.ConditionCel == nil || *target.ConditionCel == "" {
		return fmt.Errorf("%w: conditional role manager cannot revoke unconditional binding", ErrPermissionDenied)
	}

	if hasConditionalBindingManage(ctx, actor, scopeType, teamSlug, func(effCond string) bool {
		return effCond == strings.TrimSpace(*target.ConditionCel)
	}) {
		return nil
	}
	return fmt.Errorf("%w: missing %s", ErrPermissionDenied, PermissionIAMBindingsManage)
}

func authorizeUnconditionalBindingManagement(ctx context.Context, actor Principal, scopeType ScopeType, teamSlug *slug.Slug) error {
	if scopeType == ScopeTenant {
		return AuthorizePrincipal(ctx, actor, TenantTargetCheck(PermissionIAMBindingsManage))
	}
	if teamSlug == nil || *teamSlug == "" {
		return fmt.Errorf("%w: team slug is required", ErrInvalidTarget)
	}
	req, err := TeamTargetCheck(PermissionIAMBindingsManage, *teamSlug, TargetKindRoleBinding, teamSlug.String())
	if err != nil {
		return err
	}
	return AuthorizePrincipal(ctx, actor, req)
}

func hasConditionalBindingManage(ctx context.Context, actor Principal, scopeType ScopeType, teamSlug *slug.Slug, checkCond func(effCond string) bool) bool {
	var teams []slug.Slug
	if teamSlug != nil && *teamSlug != "" {
		teams = []slug.Slug{*teamSlug}
	}
	snap, err := loadPolicySnapshot(ctx, actor, teams)
	if err != nil {
		return false
	}
	for _, b := range snap.bindings {
		if b.RevokedAt != nil || (b.ExpiresAt != nil && !snap.now.Before(*b.ExpiresAt)) {
			continue
		}
		if scopeType == ScopeTenant && b.ScopeType != ScopeTenant {
			continue
		}
		if scopeType == ScopeTeam && !scopeMatchesTarget(b.ScopeType, b.ScopeTeamSlug, teamSlug) {
			continue
		}
		role := snap.roles[b.RoleID]
		if role == nil || !roleHasPermission(role, PermissionIAMBindingsManage) {
			continue
		}
		for _, lim := range b.Limits {
			if lim.Permission != PermissionIAMBindingsManage {
				continue
			}
			if lim.MaxExpiresAt != nil && !snap.now.Before(*lim.MaxExpiresAt) {
				continue
			}
			effCond := combineConditions(lim.ConditionCEL, b.ConditionCEL)
			if effCond == nil || checkCond(*effCond) {
				return true
			}
		}
	}
	return false
}

func ensureActorHasPermissionScope(ctx context.Context, actor Principal, perm Permission, scopeType ScopeType, teamSlug *slug.Slug) error {
	var teams []slug.Slug
	if teamSlug != nil {
		teams = []slug.Slug{*teamSlug}
	}
	snap, err := loadPolicySnapshot(ctx, actor, teams)
	if err != nil {
		return err
	}
	for _, b := range snap.bindings {
		if !scopeMatchesTarget(b.ScopeType, b.ScopeTeamSlug, teamSlug) {
			continue
		}
		if scopeType == ScopeTenant && b.ScopeType != ScopeTenant {
			continue
		}
		role := snap.roles[b.RoleID]
		if role == nil || !roleHasDelegatablePermission(role, perm) {
			continue
		}
		for _, lim := range b.Limits {
			if lim.Permission == perm && lim.CanDelegate && (lim.MaxExpiresAt == nil || snap.now.Before(*lim.MaxExpiresAt)) {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: missing delegation authority for %s", ErrDelegationDenied, perm)
}

func computeDelegationLimits(
	ctx context.Context,
	actor Principal,
	isSelfGrant bool,
	targetRole *RoleDefinition,
	targetScope ScopeType,
	targetTeam *slug.Slug,
	recipientCondition *string,
	recipientExpiresAt *time.Time,
	now time.Time,
) ([]BindingLimit, error) {
	var teams []slug.Slug
	if targetTeam != nil && *targetTeam != "" {
		teams = []slug.Slug{*targetTeam}
	}

	snap, err := loadPolicySnapshot(ctx, actor, teams)
	if err != nil {
		return nil, err
	}

	var planned []BindingLimit
	applicablePermCount := 0

	for _, rp := range targetRole.Permissions {
		spec, ok := LookupPermission(rp.Permission)
		if !ok || !spec.SupportsScope(targetScope) {
			continue
		}
		applicablePermCount++

		var permLimits []BindingLimit
		sawCandidate := false
		sawExpiryMismatch := false
		sawUnconditionalOnConditionalDelegator := false

		for _, b := range snap.bindings {
			if b.RevokedAt != nil || (b.ExpiresAt != nil && !now.Before(*b.ExpiresAt)) {
				continue
			}
			if targetScope == ScopeTenant && b.ScopeType != ScopeTenant {
				continue
			}
			if targetScope == ScopeTeam && !scopeMatchesTarget(b.ScopeType, b.ScopeTeamSlug, targetTeam) {
				continue
			}

			grantorRole := snap.roles[b.RoleID]
			grantorEntry, canDel := lookupDelegatableEntry(grantorRole, rp.Permission)
			if !canDel {
				continue
			}
			// Prevent a delegator who holds delegate-only authority (such as Tenant administrator
			// for team-strict sensitive permissions) from self-granting use permission.
			if isSelfGrant && !grantorEntry.AllowUse {
				continue
			}

			for _, lim := range b.Limits {
				if lim.Permission != rp.Permission || !lim.CanDelegate {
					continue
				}
				if lim.MaxExpiresAt != nil && !now.Before(*lim.MaxExpiresAt) {
					continue
				}
				if targetScope == ScopeTenant && lim.ScopeType != ScopeTenant {
					continue
				}
				if targetScope == ScopeTeam && !scopeMatchesTarget(lim.ScopeType, lim.TeamSlug, targetTeam) {
					continue
				}
				sawCandidate = true

				effMaxExpires := earliestTime(b.ExpiresAt, lim.MaxExpiresAt)
				if effMaxExpires != nil {
					if recipientExpiresAt == nil || recipientExpiresAt.UTC().After(*effMaxExpires) {
						sawExpiryMismatch = true
						continue
					}
				}

				effCond := combineConditions(lim.ConditionCEL, b.ConditionCEL)
				if effCond != nil {
					if recipientCondition == nil {
						sawUnconditionalOnConditionalDelegator = true
						continue
					}
					if contradictsConditionLiterals(ctx, *effCond, *recipientCondition, targetTeam, spec.TargetKind) {
						continue
					}
				}

				srcID := b.ID
				permLimits = append(permLimits, BindingLimit{
					Permission:      rp.Permission,
					CanDelegate:     rp.CanDelegate,
					SourceBindingID: &srcID,
					ScopeType:       targetScope,
					TeamSlug:        targetTeam,
					ConditionCEL:    effCond,
					MaxExpiresAt:    effMaxExpires,
				})
			}
		}

		if len(permLimits) == 0 {
			if sawExpiryMismatch {
				return nil, fmt.Errorf("%w: requested expiry exceeds grantor delegation deadline for %s", ErrDelegationDenied, rp.Permission)
			}
			if sawUnconditionalOnConditionalDelegator {
				return nil, fmt.Errorf("%w: conditional delegator must specify a condition within scope for %s", ErrDelegationDenied, rp.Permission)
			}
			if sawCandidate {
				return nil, fmt.Errorf("%w: requested condition exceeds grantor delegation condition for %s", ErrDelegationDenied, rp.Permission)
			}
			return nil, fmt.Errorf("%w: caller cannot delegate permission %s", ErrDelegationDenied, rp.Permission)
		}

		planned = append(planned, permLimits...)
	}

	if applicablePermCount == 0 {
		return nil, fmt.Errorf("%w: role has no permissions applicable to %s scope", ErrRoleVisibility, targetScope)
	}

	return planned, nil
}

func roleHasDelegatablePermission(role *RoleDefinition, perm Permission) bool {
	_, ok := lookupDelegatableEntry(role, perm)
	return ok
}

func lookupDelegatableEntry(role *RoleDefinition, perm Permission) (RolePermissionEntry, bool) {
	if role == nil {
		return RolePermissionEntry{}, false
	}
	for _, rp := range role.Permissions {
		if rp.Permission == perm && rp.CanDelegate {
			return rp, true
		}
	}
	return RolePermissionEntry{}, false
}

func samePrincipal(a, b Principal) bool {
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case PrincipalUser:
		return a.UserID != uuid.Nil && a.UserID == b.UserID
	case PrincipalServiceAccount:
		return a.ServiceAccount != uuid.Nil && a.ServiceAccount == b.ServiceAccount
	case PrincipalGitHubRepository:
		if a.RepositoryID != "" && b.RepositoryID != "" {
			return a.RepositoryID == b.RepositoryID
		}
		return strings.EqualFold(a.RepositoryName, b.RepositoryName)
	default:
		return false
	}
}

func samePrincipalAsRow(a Principal, row *iamsql.IamBinding) bool {
	if string(a.Kind) != row.PrincipalKind {
		return false
	}
	switch a.Kind {
	case PrincipalUser:
		return row.UserID != nil && *row.UserID == a.UserID
	case PrincipalServiceAccount:
		return row.ServiceAccountID != nil && *row.ServiceAccountID == a.ServiceAccount
	case PrincipalGitHubRepository:
		if a.RepositoryID != "" && row.GithubRepositoryID != nil && *row.GithubRepositoryID != "" {
			return *row.GithubRepositoryID == a.RepositoryID
		}
		return row.GithubRepositoryName != nil && strings.EqualFold(*row.GithubRepositoryName, a.RepositoryName)
	default:
		return false
	}
}

func earliestTime(a, b *time.Time) *time.Time {
	switch {
	case a == nil && b == nil:
		return nil
	case a == nil:
		u := b.UTC()
		return &u
	case b == nil:
		u := a.UTC()
		return &u
	default:
		ua, ub := a.UTC(), b.UTC()
		if ua.Before(ub) {
			return &ua
		}
		return &ub
	}
}

func combineConditions(a, b *string) *string {
	var ca, cb string
	if a != nil {
		ca = strings.TrimSpace(*a)
	}
	if b != nil {
		cb = strings.TrimSpace(*b)
	}
	switch {
	case ca == "" && cb == "":
		return nil
	case ca == "":
		return &cb
	case cb == "" || ca == cb:
		return &ca
	default:
		combined := fmt.Sprintf("(%s) && (%s)", ca, cb)
		return &combined
	}
}

// contradictsConditionLiterals checks string literals appearing in recipientExpr as
// candidate environment probes when neither condition requires labels. If a probe satisfies
// recipientExpr while violating delegatorExpr, the recipient expression reaches outside
// the delegator's allowed environment set.
func contradictsConditionLiterals(ctx context.Context, delegatorExpr, recipientExpr string, teamSlug *slug.Slug, kind TargetKind) bool {
	delComp, err := getOrCompileCondition(delegatorExpr)
	if err != nil || delComp.usesLabels {
		return false
	}
	recComp, err := getOrCompileCondition(recipientExpr)
	if err != nil || recComp.usesLabels {
		return false
	}

	env, err := getCELEnv()
	if err != nil {
		return false
	}
	parsed, issues := env.Parse(recipientExpr)
	if issues != nil && issues.Err() != nil {
		return false
	}

	var literals []string
	collectStringLiterals(parsed.NativeRep().Expr(), &literals)
	if len(literals) == 0 {
		return false
	}

	var ts slug.Slug
	if teamSlug != nil {
		ts = *teamSlug
	}

	for _, lit := range literals {
		probe := ResourceAttributes{
			Team:           ts,
			Environment:    lit,
			Kind:           kind,
			Name:           "probe",
			Labels:         map[string]string{},
			LabelsResolved: true,
		}
		recOK, err := evalCondition(ctx, recipientExpr, probe)
		if err != nil || !recOK {
			continue
		}
		delOK, err := evalCondition(ctx, delegatorExpr, probe)
		if err == nil && !delOK {
			return true
		}
	}
	return false
}

func collectStringLiterals(e celast.Expr, out *[]string) {
	if e == nil || e.Kind() == celast.UnspecifiedExprKind {
		return
	}
	switch e.Kind() {
	case celast.LiteralKind:
		if s, ok := e.AsLiteral().Value().(string); ok && s != "" && !slices.Contains(*out, s) {
			*out = append(*out, s)
		}
	case celast.SelectKind:
		collectStringLiterals(e.AsSelect().Operand(), out)
	case celast.CallKind:
		call := e.AsCall()
		if call.IsMemberFunction() {
			collectStringLiterals(call.Target(), out)
		}
		for _, arg := range call.Args() {
			collectStringLiterals(arg, out)
		}
	case celast.ListKind:
		for _, el := range e.AsList().Elements() {
			collectStringLiterals(el, out)
		}
	case celast.MapKind:
		for _, entry := range e.AsMap().Entries() {
			if entry.Kind() == celast.MapEntryKind {
				me := entry.AsMapEntry()
				collectStringLiterals(me.Key(), out)
				collectStringLiterals(me.Value(), out)
			}
		}
	case celast.ComprehensionKind:
		comp := e.AsComprehension()
		collectStringLiterals(comp.IterRange(), out)
		collectStringLiterals(comp.AccuInit(), out)
		collectStringLiterals(comp.LoopCondition(), out)
		collectStringLiterals(comp.LoopStep(), out)
		collectStringLiterals(comp.Result(), out)
	}
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
