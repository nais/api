package iam

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nais/api/internal/auth/iam/iamsql"
	"github.com/nais/api/internal/database"
	"github.com/nais/api/internal/slug"
)

var (
	ErrRoleNotFound       = errors.New("iam role not found")
	ErrRoleAlreadyExists  = errors.New("iam role with that name already exists in scope")
	ErrPredefinedRole     = errors.New("predefined role cannot be modified or deleted")
	ErrRoleVisibility     = errors.New("role is not usable in target scope")
	ErrBindingNotFound    = errors.New("iam binding not found")
	ErrExpiredDeadline    = errors.New("binding expiry must be in the future")
	ErrDelegationDenied   = errors.New("caller is not authorized to delegate requested permissions or limits")
	ErrPermissionDenied   = errors.New("permission denied")
	ErrStoreNotConfigured = errors.New("iam store not configured in context")
)

type Clock func() time.Time

type contextKey int

const stateKey contextKey = iota

type contextState struct {
	querier           *iamsql.Queries
	clock             Clock
	mode              EnforcementMode
	shadowObserver    ShadowObserver
	teamGroupResolver TeamGroupResolver
}

type Option func(*contextState)

func WithClock(clock Clock) Option {
	return func(s *contextState) {
		if clock != nil {
			s.clock = clock
		}
	}
}

func NewContext(ctx context.Context, pool *pgxpool.Pool, opts ...Option) context.Context {
	st := &contextState{
		querier: iamsql.New(pool),
		clock:   func() time.Time { return time.Now().UTC() },
		mode:    ModeShadow,
	}
	for _, opt := range opts {
		opt(st)
	}
	return context.WithValue(ctx, stateKey, st)
}

func HasContext(ctx context.Context) bool {
	st, ok := ctx.Value(stateKey).(*contextState)
	return ok && st != nil && st.querier != nil
}

func nowUTC(ctx context.Context) time.Time {
	if st, ok := ctx.Value(stateKey).(*contextState); ok && st != nil && st.clock != nil {
		return st.clock().UTC()
	}
	return time.Now().UTC()
}

func db(ctx context.Context) (*iamsql.Queries, error) {
	st, ok := ctx.Value(stateKey).(*contextState)
	if !ok || st == nil || st.querier == nil {
		return nil, ErrStoreNotConfigured
	}
	if tx := database.TransactionFromContext(ctx); tx != nil {
		return st.querier.WithTx(tx), nil
	}
	return st.querier, nil
}

type BindingLimit struct {
	ID              uuid.UUID
	BindingID       uuid.UUID
	Permission      Permission
	SourceBindingID *uuid.UUID
	ScopeType       ScopeType
	TeamSlug        *slug.Slug
	ConditionCEL    *string
	MaxExpiresAt    *time.Time
}

type Binding struct {
	ID                   uuid.UUID
	PrincipalKind        PrincipalKind
	UserID               *uuid.UUID
	ServiceAccountID     *uuid.UUID
	GitHubRepositoryName *string
	GitHubRepositoryID   *string
	RoleID               uuid.UUID
	ScopeType            ScopeType
	ScopeTeamSlug        *slug.Slug
	ConditionCEL         *string
	ExpiresAt            *time.Time
	SyncExternal         bool
	Source               BindingSource
	SourceKey            string
	IssuedByKind         PrincipalKind
	IssuedByIdentity     string
	IssuedByUserID       *uuid.UUID
	RevokedAt            *time.Time
	RevokedByKind        *PrincipalKind
	RevokedByIdentity    *string
	RevokeReason         *string
	Revision             int64
	CreatedAt            time.Time
	UpdatedAt            time.Time
	Limits               []BindingLimit
}

func toTimestamptz(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

func fromTimestamptz(ts pgtype.Timestamptz) *time.Time {
	if !ts.Valid {
		return nil
	}
	u := ts.Time.UTC()
	return &u
}

func toBindingModel(row *iamsql.IamBinding, limits []BindingLimit) *Binding {
	var revokedByKind *PrincipalKind
	if row.RevokedByKind != nil {
		k := PrincipalKind(*row.RevokedByKind)
		revokedByKind = &k
	}
	return &Binding{
		ID:                   row.ID,
		PrincipalKind:        PrincipalKind(row.PrincipalKind),
		UserID:               row.UserID,
		ServiceAccountID:     row.ServiceAccountID,
		GitHubRepositoryName: row.GithubRepositoryName,
		GitHubRepositoryID:   row.GithubRepositoryID,
		RoleID:               row.RoleID,
		ScopeType:            ScopeType(row.ScopeType),
		ScopeTeamSlug:        row.ScopeTeamSlug,
		ConditionCEL:         row.ConditionCel,
		ExpiresAt:            fromTimestamptz(row.ExpiresAt),
		SyncExternal:         row.SyncExternal,
		Source:               BindingSource(row.Source),
		SourceKey:            row.SourceKey,
		IssuedByKind:         PrincipalKind(row.IssuedByKind),
		IssuedByIdentity:     row.IssuedByIdentity,
		IssuedByUserID:       row.IssuedByUserID,
		RevokedAt:            fromTimestamptz(row.RevokedAt),
		RevokedByKind:        revokedByKind,
		RevokedByIdentity:    row.RevokedByIdentity,
		RevokeReason:         row.RevokeReason,
		Revision:             row.Revision,
		CreatedAt:            row.CreatedAt.Time.UTC(),
		UpdatedAt:            row.UpdatedAt.Time.UTC(),
		Limits:               limits,
	}
}

func toBindingLimitModel(row *iamsql.IamBindingLimit) BindingLimit {
	return BindingLimit{
		ID:              row.ID,
		BindingID:       row.BindingID,
		Permission:      Permission(row.Permission),
		SourceBindingID: row.SourceBindingID,
		ScopeType:       ScopeType(row.LimitScopeType),
		TeamSlug:        row.LimitTeamSlug,
		ConditionCEL:    row.LimitConditionCel,
		MaxExpiresAt:    fromTimestamptz(row.MaxExpiresAt),
	}
}

func GetRole(ctx context.Context, roleID uuid.UUID) (*RoleDefinition, error) {
	if pre, ok := LookupPredefinedRole(roleID); ok {
		return &pre, nil
	}

	q, err := db(ctx)
	if err != nil {
		return nil, err
	}

	row, err := q.GetCustomRoleByID(ctx, roleID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRoleNotFound
		}
		return nil, err
	}

	permRows, err := q.ListCustomRolePermissions(ctx, roleID)
	if err != nil {
		return nil, err
	}

	perms := make([]RolePermissionEntry, 0, len(permRows))
	for _, pr := range permRows {
		p := Permission(pr.Permission)
		if _, ok := LookupPermission(p); !ok {
			continue
		}
		perms = append(perms, RolePermissionEntry{
			Permission:  p,
			AllowUse:    true,
			CanDelegate: pr.CanDelegate,
		})
	}

	return &RoleDefinition{
		ID:            row.ID,
		OwnerScope:    RoleOwnerScope(row.OwnerScope),
		OwnerTeamSlug: row.OwnerTeamSlug,
		Name:          row.Name,
		Description:   row.Description,
		Revision:      row.Revision,
		Permissions:   perms,
	}, nil
}

func resolveRolesByIDs(ctx context.Context, q *iamsql.Queries, roleIDs []uuid.UUID) (map[uuid.UUID]*RoleDefinition, error) {
	out := make(map[uuid.UUID]*RoleDefinition, len(roleIDs))
	var customIDs []uuid.UUID
	seenCustom := make(map[uuid.UUID]struct{})

	for _, id := range roleIDs {
		if _, exists := out[id]; exists {
			continue
		}
		if pre, ok := LookupPredefinedRole(id); ok {
			r := pre
			out[id] = &r
			continue
		}
		if _, seen := seenCustom[id]; !seen {
			seenCustom[id] = struct{}{}
			customIDs = append(customIDs, id)
		}
	}

	if len(customIDs) == 0 {
		return out, nil
	}

	roleRows, err := q.ListCustomRolesByIDs(ctx, customIDs)
	if err != nil {
		return nil, err
	}
	permRows, err := q.ListPermissionsForCustomRoles(ctx, customIDs)
	if err != nil {
		return nil, err
	}

	permsByRole := make(map[uuid.UUID][]RolePermissionEntry, len(roleRows))
	for _, pr := range permRows {
		p := Permission(pr.Permission)
		if _, ok := LookupPermission(p); !ok {
			continue
		}
		permsByRole[pr.RoleID] = append(permsByRole[pr.RoleID], RolePermissionEntry{
			Permission:  p,
			AllowUse:    true,
			CanDelegate: pr.CanDelegate,
		})
	}

	for _, row := range roleRows {
		out[row.ID] = &RoleDefinition{
			ID:            row.ID,
			OwnerScope:    RoleOwnerScope(row.OwnerScope),
			OwnerTeamSlug: row.OwnerTeamSlug,
			Name:          row.Name,
			Description:   row.Description,
			Revision:      row.Revision,
			Permissions:   permsByRole[row.ID],
		}
	}

	return out, nil
}

func ListVisibleRoles(ctx context.Context, teamSlug *slug.Slug) ([]RoleDefinition, error) {
	q, err := db(ctx)
	if err != nil {
		return nil, err
	}

	predefined := PredefinedRoles()
	customRows, err := q.ListVisibleCustomRoles(ctx, teamSlug)
	if err != nil {
		return nil, err
	}
	if len(customRows) == 0 {
		return predefined, nil
	}

	customIDs := make([]uuid.UUID, len(customRows))
	for i, r := range customRows {
		customIDs[i] = r.ID
	}
	permRows, err := q.ListPermissionsForCustomRoles(ctx, customIDs)
	if err != nil {
		return nil, err
	}
	permsByRole := make(map[uuid.UUID][]RolePermissionEntry, len(customRows))
	for _, pr := range permRows {
		p := Permission(pr.Permission)
		if _, ok := LookupPermission(p); !ok {
			continue
		}
		permsByRole[pr.RoleID] = append(permsByRole[pr.RoleID], RolePermissionEntry{
			Permission:  p,
			AllowUse:    true,
			CanDelegate: pr.CanDelegate,
		})
	}

	out := make([]RoleDefinition, 0, len(predefined)+len(customRows))
	out = append(out, predefined...)
	for _, r := range customRows {
		out = append(out, RoleDefinition{
			ID:            r.ID,
			OwnerScope:    RoleOwnerScope(r.OwnerScope),
			OwnerTeamSlug: r.OwnerTeamSlug,
			Name:          r.Name,
			Description:   r.Description,
			Revision:      r.Revision,
			Permissions:   permsByRole[r.ID],
		})
	}
	return out, nil
}

func validateCustomRolePermissions(ownerScope RoleOwnerScope, entries []RolePermissionEntry) ([]RolePermissionEntry, error) {
	if len(entries) == 0 {
		return nil, fmt.Errorf("custom role must contain at least one permission")
	}

	requiredScope := ScopeTeam
	if ownerScope == RoleOwnerTenant {
		requiredScope = ScopeTenant
	}

	dedup := make(map[Permission]bool, len(entries))
	for _, entry := range entries {
		spec, ok := LookupPermission(entry.Permission)
		if !ok {
			return nil, fmt.Errorf("unknown permission %q", entry.Permission)
		}
		if ownerScope == RoleOwnerTeam && !spec.SupportsScope(ScopeTeam) {
			return nil, fmt.Errorf("permission %q is not applicable to team roles", entry.Permission)
		}
		if ownerScope == RoleOwnerTenant && !spec.SupportsScope(ScopeTenant) && !spec.SupportsScope(ScopeTeam) {
			return nil, fmt.Errorf("permission %q is not applicable to %s roles", entry.Permission, requiredScope)
		}
		dedup[entry.Permission] = dedup[entry.Permission] || entry.CanDelegate
	}

	normalized := make([]RolePermissionEntry, 0, len(dedup))
	for perm, canDel := range dedup {
		normalized = append(normalized, RolePermissionEntry{
			Permission:  perm,
			AllowUse:    true,
			CanDelegate: canDel,
		})
	}
	slices.SortFunc(normalized, func(a, b RolePermissionEntry) int {
		return cmp.Compare(a.Permission, b.Permission)
	})
	return normalized, nil
}

func ValidateRoleScopeBinding(role *RoleDefinition, scopeType ScopeType, scopeTeamSlug *slug.Slug) error {
	if role == nil {
		return ErrRoleNotFound
	}
	switch scopeType {
	case ScopeTenant:
		if scopeTeamSlug != nil {
			return fmt.Errorf("tenant binding must not set team slug")
		}
		if role.OwnerScope == RoleOwnerTeam {
			return fmt.Errorf("%w: team role %q cannot be bound at tenant scope", ErrRoleVisibility, role.Name)
		}
		hasTenantApplicable := false
		for _, rp := range role.Permissions {
			if spec, ok := LookupPermission(rp.Permission); ok && spec.SupportsScope(ScopeTenant) {
				hasTenantApplicable = true
				break
			}
		}
		if !hasTenantApplicable {
			return fmt.Errorf("%w: role %q has no permissions applicable at tenant scope", ErrRoleVisibility, role.Name)
		}
	case ScopeTeam:
		if scopeTeamSlug == nil || *scopeTeamSlug == "" {
			return fmt.Errorf("team binding requires team slug")
		}
		if role.OwnerScope == RoleOwnerTeam {
			if role.OwnerTeamSlug == nil || *role.OwnerTeamSlug != *scopeTeamSlug {
				return fmt.Errorf("%w: team role %q belongs to another team", ErrRoleVisibility, role.Name)
			}
		}
		hasTeamApplicable := false
		for _, rp := range role.Permissions {
			if spec, ok := LookupPermission(rp.Permission); ok && spec.SupportsScope(ScopeTeam) {
				hasTeamApplicable = true
				break
			}
		}
		if !hasTeamApplicable {
			return fmt.Errorf("%w: role %q has no permissions applicable at team scope", ErrRoleVisibility, role.Name)
		}
	default:
		return fmt.Errorf("unsupported binding scope %q", scopeType)
	}
	return nil
}

func recordAudit(ctx context.Context, q *iamsql.Queries, actor Principal, action string, scope ScopeType, teamSlug *slug.Slug, roleID, bindingID *uuid.UUID, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return fmt.Errorf("marshal iam audit details: %w", err)
	}
	actorKind := actor.Kind
	if actorKind == PrincipalGitHubRepository {
		actorKind = PrincipalServiceAccount
	}
	_, err = q.InsertAuditEntry(ctx, iamsql.InsertAuditEntryParams{
		ActorKind:       string(actorKind),
		ActorIdentity:   actor.Identity,
		Action:          action,
		ScopeType:       string(scope),
		ScopeTeamSlug:   teamSlug,
		TargetRoleID:    roleID,
		TargetBindingID: bindingID,
		Details:         raw,
	})
	return err
}

func insertUnrestrictedLimitsForRole(ctx context.Context, q *iamsql.Queries, bindingID uuid.UUID, role *RoleDefinition, scopeType ScopeType, teamSlug *slug.Slug, condition *string, maxExpires *time.Time, sourceBindingID *uuid.UUID) ([]BindingLimit, error) {
	limits := make([]BindingLimit, 0, len(role.Permissions))
	for _, rp := range role.Permissions {
		spec, ok := LookupPermission(rp.Permission)
		if !ok {
			continue
		}
		if !spec.SupportsScope(scopeType) && !rp.CanDelegate {
			continue
		}
		row, err := q.InsertBindingLimit(ctx, iamsql.InsertBindingLimitParams{
			BindingID:         bindingID,
			Permission:        string(rp.Permission),
			SourceBindingID:   sourceBindingID,
			LimitScopeType:    string(scopeType),
			LimitTeamSlug:     teamSlug,
			LimitConditionCel: condition,
			MaxExpiresAt:      toTimestamptz(maxExpires),
		})
		if err != nil {
			return nil, err
		}
		limits = append(limits, toBindingLimitModel(row))
	}
	return limits, nil
}

// BootstrapTenantAdmin establishes or refreshes an audited BOOTSTRAP binding of the
// predefined Tenant administrator role for initial tenant setup or break-glass recovery,
// without introducing any special runtime evaluator bypass.
func BootstrapTenantAdmin(ctx context.Context, userID uuid.UUID, reason string) (*Binding, error) {
	if userID == uuid.Nil {
		return nil, fmt.Errorf("userID is required")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, fmt.Errorf("bootstrap reason is required")
	}

	role, ok := LookupPredefinedRole(RoleIDTenantAdmin)
	if !ok {
		return nil, ErrRoleNotFound
	}

	var result *Binding
	err := database.Transaction(ctx, func(ctx context.Context) error {
		q, err := db(ctx)
		if err != nil {
			return err
		}

		existing, err := q.FindActiveAutomatedBinding(ctx, iamsql.FindActiveAutomatedBindingParams{
			Source:        string(BindingSourceBootstrap),
			SourceKey:     "tenant_bootstrap",
			PrincipalKind: string(PrincipalUser),
			UserID:        &userID,
			RoleID:        RoleIDTenantAdmin,
			ScopeType:     string(ScopeTenant),
		})
		if err == nil {
			limitRows, lErr := q.ListLimitsForBindings(ctx, []uuid.UUID{existing.ID})
			if lErr != nil {
				return lErr
			}
			limits := make([]BindingLimit, len(limitRows))
			for i, lr := range limitRows {
				limits[i] = toBindingLimitModel(lr)
			}
			result = toBindingModel(existing, limits)
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		sys := SystemPrincipal("bootstrap")
		created, err := q.CreateBinding(ctx, iamsql.CreateBindingParams{
			PrincipalKind:    string(PrincipalUser),
			UserID:           &userID,
			RoleID:           RoleIDTenantAdmin,
			ScopeType:        string(ScopeTenant),
			SyncExternal:     false,
			Source:           string(BindingSourceBootstrap),
			SourceKey:        "tenant_bootstrap",
			IssuedByKind:     string(sys.Kind),
			IssuedByIdentity: sys.Identity,
		})
		if err != nil {
			return err
		}

		limits, err := insertUnrestrictedLimitsForRole(ctx, q, created.ID, &role, ScopeTenant, nil, nil, nil, nil)
		if err != nil {
			return err
		}

		if err := recordAudit(ctx, q, sys, "BOOTSTRAP_TENANT_ADMIN", ScopeTenant, nil, &role.ID, &created.ID, map[string]any{
			"userID": userID.String(),
			"reason": reason,
		}); err != nil {
			return err
		}

		result = toBindingModel(created, limits)
		return nil
	})
	return result, err
}

// ReconcileDirectoryAdminGroup reconciles source-tagged DIRECTORY_SYNC bindings for
// Tenant administrator without affecting MANUAL or BOOTSTRAP bindings.
func ReconcileDirectoryAdminGroup(ctx context.Context, sourceKey string, adminUserIDs []uuid.UUID) (added int, revoked int, err error) {
	sourceKey = strings.TrimSpace(sourceKey)
	if sourceKey == "" {
		return 0, 0, fmt.Errorf("sourceKey is required")
	}

	role, ok := LookupPredefinedRole(RoleIDTenantAdmin)
	if !ok {
		return 0, 0, ErrRoleNotFound
	}

	now := nowUTC(ctx)
	sys := SystemPrincipal("usersync")

	uniqueIDs := make([]uuid.UUID, 0, len(adminUserIDs))
	seen := make(map[uuid.UUID]struct{}, len(adminUserIDs))
	for _, uid := range adminUserIDs {
		if uid == uuid.Nil {
			continue
		}
		if _, dup := seen[uid]; !dup {
			seen[uid] = struct{}{}
			uniqueIDs = append(uniqueIDs, uid)
		}
	}

	err = database.Transaction(ctx, func(ctx context.Context) error {
		q, err := db(ctx)
		if err != nil {
			return err
		}

		revokeReason := "removed from directory admin group"
		revokedRows, err := q.RevokeAutomatedUserBindingsNotInSet(ctx, iamsql.RevokeAutomatedUserBindingsNotInSetParams{
			RevokedAt:     pgtype.Timestamptz{Time: now, Valid: true},
			ActorIdentity: sys.Identity,
			RevokeReason:  &revokeReason,
			Source:        string(BindingSourceDirectorySync),
			SourceKey:     sourceKey,
			RoleID:        RoleIDTenantAdmin,
			ScopeType:     string(ScopeTenant),
			KeepUserIds:   uniqueIDs,
		})
		if err != nil {
			return err
		}
		for _, r := range revokedRows {
			revoked++
			if err := recordAudit(ctx, q, sys, "DIRECTORY_SYNC_REVOKE", ScopeTenant, nil, &role.ID, &r.ID, map[string]any{
				"sourceKey": sourceKey,
				"userID":    r.UserID,
			}); err != nil {
				return err
			}
		}

		for _, uid := range uniqueIDs {
			u := uid
			_, err := q.FindActiveAutomatedBinding(ctx, iamsql.FindActiveAutomatedBindingParams{
				Source:        string(BindingSourceDirectorySync),
				SourceKey:     sourceKey,
				PrincipalKind: string(PrincipalUser),
				UserID:        &u,
				RoleID:        RoleIDTenantAdmin,
				ScopeType:     string(ScopeTenant),
			})
			if err == nil {
				continue
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}

			created, err := q.CreateBinding(ctx, iamsql.CreateBindingParams{
				PrincipalKind:    string(PrincipalUser),
				UserID:           &u,
				RoleID:           RoleIDTenantAdmin,
				ScopeType:        string(ScopeTenant),
				SyncExternal:     false,
				Source:           string(BindingSourceDirectorySync),
				SourceKey:        sourceKey,
				IssuedByKind:     string(sys.Kind),
				IssuedByIdentity: sys.Identity,
			})
			if err != nil {
				return err
			}
			if _, err := insertUnrestrictedLimitsForRole(ctx, q, created.ID, &role, ScopeTenant, nil, nil, nil, nil); err != nil {
				return err
			}
			if err := recordAudit(ctx, q, sys, "DIRECTORY_SYNC_GRANT", ScopeTenant, nil, &role.ID, &created.ID, map[string]any{
				"sourceKey": sourceKey,
				"userID":    u.String(),
			}); err != nil {
				return err
			}
			added++
		}

		return nil
	})
	return added, revoked, err
}

func PinRepositoryID(ctx context.Context, repositoryName, repositoryID string) error {
	if repositoryName == "" || repositoryID == "" || !HasContext(ctx) {
		return nil
	}
	q, err := db(ctx)
	if err != nil {
		return err
	}
	return q.PinRepositoryIDOnBindings(ctx, iamsql.PinRepositoryIDOnBindingsParams{
		GithubRepositoryName: repositoryName,
		GithubRepositoryID:   &repositoryID,
	})
}
