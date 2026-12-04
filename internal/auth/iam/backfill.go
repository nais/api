package iam

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/auth/iam/iamsql"
	"github.com/nais/api/internal/database"
	"github.com/nais/api/internal/slug"
)

type BackfillReport struct {
	AdminsSynced         int
	AdminsRevoked        int
	UserBindingsCreated  int
	UserBindingsRevoked  int
	SABindingsCreated    int
	SABindingsRevoked    int
	RepoBindingsCreated  int
	RepoBindingsUpdated  int
	RepoBindingsRevoked  int
	UnmappedIdentities   []string
	UnpinnedRepositories []string
}

type legacyUserRoleRow struct {
	userID   uuid.UUID
	roleName string
	teamSlug *slug.Slug
}

type legacySARoleRow struct {
	saID     uuid.UUID
	saName   string
	roleName string
	teamSlug *slug.Slug
}

type legacyRepoRow struct {
	teamSlug slug.Slug
	repoName string
	repoID   *string
}

const legacyUserRolesSourceKey = "legacy_user_roles"

func (b *Binding) fromLegacyTeamMembership() bool {
	return b.Source == BindingSourceMigrationBackfill && b.SourceKey == legacyUserRolesSourceKey &&
		b.PrincipalKind == PrincipalUser && b.ScopeType == ScopeTeam && isPredefinedTeamRole(b.RoleID)
}

func removeLegacyRoleForGrant(ctx context.Context, q *iamsql.Queries, binding *Binding) error {
	role := legacyTeamRoleMember
	if binding.RoleID == RoleIDTeamOwner {
		role = legacyTeamRoleOwner
	}
	// Remove the original role so legacy checks cannot bypass the IAM change or backfill undo it.
	return q.DeleteLegacyUserTeamRole(ctx, iamsql.DeleteLegacyUserTeamRoleParams{
		UserID: *binding.UserID, TeamSlug: *binding.ScopeTeamSlug, RoleName: role,
	})
}

// RevokeLegacyTeamMemberGrants is called in the same transaction that removes legacy team membership.
func RevokeLegacyTeamMemberGrants(ctx context.Context, actor, recipient Principal, team slug.Slug) error {
	_, err := revokeLegacyTeamMemberGrants(ctx, actor, recipient, team, nil, "removed from legacy team membership")
	return err
}

// GrantTeamCreatorOwnership records the Owner grant alongside the legacy membership
// in the transaction creating a new team. It does not authorize changes to existing teams.
func GrantTeamCreatorOwnership(ctx context.Context, creator Principal, team slug.Slug) error {
	if creator.Kind != PrincipalUser || !creator.Valid() {
		return fmt.Errorf("%w: team creator must be a user", ErrInvalidTarget)
	}
	_, err := ensureLegacyTeamMemberGrant(ctx, creator, creator, team, RoleIDTeamOwner)
	return err
}

// ChangeLegacyTeamMemberGrantRole replaces a copied grant in the transaction changing the legacy role.
func ChangeLegacyTeamMemberGrantRole(ctx context.Context, actor, recipient Principal, team slug.Slug, roleName string) error {
	roleID, ok := PredefinedRoleIDForLegacyName(roleName)
	if !ok || !isPredefinedTeamRole(roleID) {
		return fmt.Errorf("%w: invalid legacy membership role %q", ErrInvalidTarget, roleName)
	}
	revoked, err := revokeLegacyTeamMemberGrants(ctx, actor, recipient, team, &roleID, "legacy team membership role changed")
	if err != nil || revoked == 0 {
		return err
	}
	created, err := ensureLegacyTeamMemberGrant(ctx, actor, recipient, team, roleID)
	if err != nil || !created {
		return err
	}
	return recordGrantActivity(ctx, actor, activitylog.ActivityLogEntryActionAdded, RecipientGrantScope{
		Principal: recipient, Scope: ScopeTeam, Team: &team,
	}, roleID)
}

func ensureLegacyTeamMemberGrant(ctx context.Context, actor, recipient Principal, team slug.Slug, roleID uuid.UUID) (bool, error) {
	role, _ := LookupPredefinedRole(roleID)
	permissions, err := permissionsForLegacyBinding(role, ScopeTeam, &team)
	if err != nil {
		return false, err
	}
	q, err := db(ctx)
	if err != nil {
		return false, err
	}
	issuer := actor
	if issuer.Kind == PrincipalGitHubRepository {
		issuer.Kind = PrincipalServiceAccount
	}
	binding, created, err := ensureLegacyUserBinding(ctx, q, issuer, recipient.UserID, roleID, ScopeTeam, &team, permissions)
	if err != nil || !created {
		return false, err
	}
	return true, recordAudit(ctx, q, actor, "BINDING_GRANTED", ScopeTeam, &team, &roleID, &binding.ID, map[string]any{
		"recipientIdentity": recipient.Identity,
		"source":            BindingSourceMigrationBackfill,
	})
}

func revokeLegacyTeamMemberGrants(ctx context.Context, actor, recipient Principal, team slug.Slug, keepRoleID *uuid.UUID, reason string) (int, error) {
	q, err := db(ctx)
	if err != nil {
		return 0, err
	}
	revokedByKind := actor.Kind
	if revokedByKind == PrincipalGitHubRepository {
		revokedByKind = PrincipalServiceAccount
	}
	revoked, err := q.RevokeLegacyTeamMemberGrants(ctx, iamsql.RevokeLegacyTeamMemberGrantsParams{
		UserID: recipient.UserID, TeamSlug: team,
		RevokedAt:         pgtype.Timestamptz{Time: nowUTC(ctx), Valid: true},
		RevokedByKind:     new(string(revokedByKind)),
		RevokedByIdentity: &actor.Identity,
		KeepRoleID:        keepRoleID,
		RevokeReason:      reason,
	})
	if err != nil {
		return 0, err
	}
	scope := RecipientGrantScope{Principal: recipient, Scope: ScopeTeam, Team: &team}
	for _, row := range revoked {
		if err := recordAudit(ctx, q, actor, "BINDING_REVOKED", ScopeTeam, &team, &row.RoleID, &row.ID, map[string]any{
			"reason": row.RevokeReason,
		}); err != nil {
			return 0, err
		}
		if err := recordGrantActivity(ctx, actor, activitylog.ActivityLogEntryActionRemoved, scope, row.RoleID); err != nil {
			return 0, err
		}
	}
	return len(revoked), nil
}

func ensureLegacyUserBinding(ctx context.Context, q *iamsql.Queries, issuer Principal, userID, roleID uuid.UUID, scope ScopeType, team *slug.Slug, permissions []string) (*iamsql.IamBinding, bool, error) {
	existing, err := q.FindActiveAutomatedBinding(ctx, iamsql.FindActiveAutomatedBindingParams{
		Source:        string(BindingSourceMigrationBackfill),
		SourceKey:     legacyUserRolesSourceKey,
		PrincipalKind: string(PrincipalUser),
		UserID:        &userID,
		RoleID:        roleID,
		ScopeType:     string(scope),
		ScopeTeamSlug: team,
	})
	if !errors.Is(err, pgx.ErrNoRows) {
		return existing, false, err
	}
	var issuerID *uuid.UUID
	if issuer.Kind == PrincipalUser {
		issuerID = &issuer.UserID
	}
	created, err := q.CreateBinding(ctx, iamsql.CreateBindingParams{
		PrincipalKind:      string(PrincipalUser),
		UserID:             &userID,
		RoleID:             roleID,
		GrantedPermissions: permissions,
		ScopeType:          string(scope),
		ScopeTeamSlug:      team,
		SyncExternal:       scope == ScopeTeam && isPredefinedTeamRole(roleID),
		Source:             string(BindingSourceMigrationBackfill),
		SourceKey:          legacyUserRolesSourceKey,
		IssuedByKind:       string(issuer.Kind),
		IssuedByIdentity:   issuer.Identity,
		IssuedByUserID:     issuerID,
	})
	return created, err == nil, err
}

func permissionsForLegacyBinding(role RoleDefinition, scope ScopeType, team *slug.Slug) ([]string, error) {
	if scope == ScopeTenant {
		if role.ID == RoleIDTeamOwner {
			return nil, ErrRoleVisibility
		}
		// Backfill keeps the previous tenant permission ceiling; a new grant can include team-only permissions.
		role.Permissions = slices.DeleteFunc(slices.Clone(role.Permissions), func(permission Permission) bool {
			spec, ok := LookupPermission(permission)
			return !ok || !spec.SupportsScope(ScopeTenant)
		})
	}
	return permissionsForBinding(&role, scope, team)
}

// BackfillFromLegacy idempotently reconciles legacy admins, user_roles,
// service_account_roles, and team_repositories into IAM bindings
// without inventing expiry timestamps or modifying MANUAL bindings.
func BackfillFromLegacy(ctx context.Context, pool *pgxpool.Pool) (*BackfillReport, error) {
	if !HasContext(ctx) {
		ctx = NewContext(ctx, pool)
	}

	report := &BackfillReport{}
	now := nowUTC(ctx)
	sys := SystemPrincipal("migration-backfill")

	// 1. Reconcile directory/legacy admins via source-tagged bindings.
	adminRows, err := pool.Query(ctx, `SELECT id FROM users WHERE admin = TRUE ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("query legacy admins: %w", err)
	}
	var adminIDs []uuid.UUID
	for adminRows.Next() {
		var id uuid.UUID
		if err := adminRows.Scan(&id); err != nil {
			adminRows.Close()
			return nil, err
		}
		adminIDs = append(adminIDs, id)
	}
	adminRows.Close()
	if err := adminRows.Err(); err != nil {
		return nil, err
	}

	addedAdmins, revokedAdmins, err := ReconcileDirectoryAdminGroup(ctx, "legacy_users_admin", adminIDs)
	if err != nil {
		return nil, fmt.Errorf("reconcile legacy admins: %w", err)
	}
	report.AdminsSynced = addedAdmins
	report.AdminsRevoked = revokedAdmins

	// 2. Reconcile user_roles, service_account_roles, and team_repositories atomically.
	err = database.Transaction(ctx, func(ctx context.Context) error {
		tx := database.TransactionFromContext(ctx)
		q, err := db(ctx)
		if err != nil {
			return err
		}

		// Hold the source rows so changes cannot finish before any copied grant is visible.
		uRows, err := tx.Query(ctx, `SELECT user_id, role_name, target_team_slug FROM user_roles ORDER BY id ASC FOR SHARE`)
		if err != nil {
			return fmt.Errorf("query user_roles: %w", err)
		}
		var legacyUsers []legacyUserRoleRow
		for uRows.Next() {
			var r legacyUserRoleRow
			if err := uRows.Scan(&r.userID, &r.roleName, &r.teamSlug); err != nil {
				uRows.Close()
				return err
			}
			legacyUsers = append(legacyUsers, r)
		}
		uRows.Close()
		if err := uRows.Err(); err != nil {
			return err
		}

		keepUserBindingIDs := make(map[uuid.UUID]struct{})
		for _, ur := range legacyUsers {
			roleID, ok := PredefinedRoleIDForLegacyName(ur.roleName)
			if !ok {
				report.UnmappedIdentities = append(report.UnmappedIdentities, fmt.Sprintf("user:%s:unknown_role:%s", ur.userID, ur.roleName))
				continue
			}
			roleDef, _ := LookupPredefinedRole(roleID)

			scopeType := ScopeTenant
			if ur.teamSlug != nil {
				scopeType = ScopeTeam
			}
			permissions, err := permissionsForLegacyBinding(roleDef, scopeType, ur.teamSlug)
			if err != nil {
				report.UnmappedIdentities = append(report.UnmappedIdentities, fmt.Sprintf("user:%s:invalid_scope:%s:%s", ur.userID, ur.roleName, scopeType))
				continue
			}

			binding, created, err := ensureLegacyUserBinding(ctx, q, sys, ur.userID, roleID, scopeType, ur.teamSlug, permissions)
			if err != nil {
				return err
			}
			keepUserBindingIDs[binding.ID] = struct{}{}
			if created {
				report.UserBindingsCreated++
			}
		}

		// Revoke stale backfilled user bindings.
		staleUserRows, err := tx.Query(ctx, `
			SELECT id, revision FROM iam_bindings
			WHERE revoked_at IS NULL AND source = 'MIGRATION_BACKFILL' AND source_key = $1
			ORDER BY id ASC
		`, legacyUserRolesSourceKey)
		if err != nil {
			return err
		}
		type bindingVersion struct {
			id       uuid.UUID
			revision int64
		}
		var staleUserBindings []bindingVersion
		for staleUserRows.Next() {
			var version bindingVersion
			if err := staleUserRows.Scan(&version.id, &version.revision); err != nil {
				staleUserRows.Close()
				return err
			}
			if _, keep := keepUserBindingIDs[version.id]; !keep {
				staleUserBindings = append(staleUserBindings, version)
			}
		}
		staleUserRows.Close()
		if err := staleUserRows.Err(); err != nil {
			return err
		}
		for _, version := range staleUserBindings {
			reason := "removed from legacy user_roles"
			if _, err := q.RevokeBinding(ctx, iamsql.RevokeBindingParams{
				ID:                version.id,
				ExpectedRevision:  &version.revision,
				RevokedAt:         pgtype.Timestamptz{Time: now, Valid: true},
				RevokedByKind:     new(string(sys.Kind)),
				RevokedByIdentity: new(sys.Identity),
				RevokeReason:      &reason,
			}); errors.Is(err, pgx.ErrNoRows) {
				continue
			} else if err != nil {
				return err
			}
			report.UserBindingsRevoked++
		}

		// Load legacy service_account_roles
		saRows, err := tx.Query(ctx, `
			SELECT sa.id, sa.name, sar.role_name, sa.team_slug
			FROM service_account_roles sar
			JOIN service_accounts sa ON sa.id = sar.service_account_id
			ORDER BY sa.id ASC, sar.role_name ASC
		`)
		if err != nil {
			return fmt.Errorf("query service_account_roles: %w", err)
		}
		var legacySAs []legacySARoleRow
		for saRows.Next() {
			var r legacySARoleRow
			if err := saRows.Scan(&r.saID, &r.saName, &r.roleName, &r.teamSlug); err != nil {
				saRows.Close()
				return err
			}
			legacySAs = append(legacySAs, r)
		}
		saRows.Close()
		if err := saRows.Err(); err != nil {
			return err
		}

		keepSABindingIDs := make(map[uuid.UUID]struct{})
		for _, sr := range legacySAs {
			roleID, ok := PredefinedRoleIDForLegacyName(sr.roleName)
			if !ok {
				report.UnmappedIdentities = append(report.UnmappedIdentities, fmt.Sprintf("service_account:%s:unknown_role:%s", sr.saName, sr.roleName))
				continue
			}
			roleDef, _ := LookupPredefinedRole(roleID)

			scopeType := ScopeTenant
			if sr.teamSlug != nil {
				scopeType = ScopeTeam
			}
			permissions, err := permissionsForLegacyBinding(roleDef, scopeType, sr.teamSlug)
			if err != nil {
				report.UnmappedIdentities = append(report.UnmappedIdentities, fmt.Sprintf("service_account:%s:invalid_scope:%s:%s", sr.saName, sr.roleName, scopeType))
				continue
			}

			sid := sr.saID
			existing, err := q.FindActiveAutomatedBinding(ctx, iamsql.FindActiveAutomatedBindingParams{
				Source:           string(BindingSourceMigrationBackfill),
				SourceKey:        "legacy_sa_roles",
				PrincipalKind:    string(PrincipalServiceAccount),
				ServiceAccountID: &sid,
				RoleID:           roleID,
				ScopeType:        string(scopeType),
				ScopeTeamSlug:    sr.teamSlug,
			})
			if err == nil {
				keepSABindingIDs[existing.ID] = struct{}{}
				continue
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}

			created, err := q.CreateBinding(ctx, iamsql.CreateBindingParams{
				PrincipalKind:      string(PrincipalServiceAccount),
				ServiceAccountID:   &sid,
				RoleID:             roleID,
				GrantedPermissions: permissions,
				ScopeType:          string(scopeType),
				ScopeTeamSlug:      sr.teamSlug,
				SyncExternal:       false,
				Source:             string(BindingSourceMigrationBackfill),
				SourceKey:          "legacy_sa_roles",
				IssuedByKind:       string(sys.Kind),
				IssuedByIdentity:   sys.Identity,
			})
			if err != nil {
				return err
			}
			keepSABindingIDs[created.ID] = struct{}{}
			report.SABindingsCreated++
		}

		staleSARows, err := tx.Query(ctx, `
			SELECT id FROM iam_bindings
			WHERE revoked_at IS NULL AND source = 'MIGRATION_BACKFILL' AND source_key = 'legacy_sa_roles'
			ORDER BY id ASC
		`)
		if err != nil {
			return err
		}
		var staleSAIDs []uuid.UUID
		for staleSARows.Next() {
			var id uuid.UUID
			if err := staleSARows.Scan(&id); err != nil {
				staleSARows.Close()
				return err
			}
			if _, keep := keepSABindingIDs[id]; !keep {
				staleSAIDs = append(staleSAIDs, id)
			}
		}
		staleSARows.Close()
		for _, id := range staleSAIDs {
			reason := "removed from legacy service_account_roles"
			if _, err := q.RevokeBinding(ctx, iamsql.RevokeBindingParams{
				ID:                id,
				RevokedAt:         pgtype.Timestamptz{Time: now, Valid: true},
				RevokedByKind:     new(string(sys.Kind)),
				RevokedByIdentity: new(sys.Identity),
				RevokeReason:      &reason,
			}); err != nil {
				return err
			}
			report.SABindingsRevoked++
		}

		// Load team_repositories
		rRows, err := tx.Query(ctx, `SELECT team_slug, github_repository, github_repository_id FROM team_repositories ORDER BY team_slug ASC, github_repository ASC`)
		if err != nil {
			return fmt.Errorf("query team_repositories: %w", err)
		}
		var legacyRepos []legacyRepoRow
		for rRows.Next() {
			var r legacyRepoRow
			if err := rRows.Scan(&r.teamSlug, &r.repoName, &r.repoID); err != nil {
				rRows.Close()
				return err
			}
			legacyRepos = append(legacyRepos, r)
		}
		rRows.Close()
		if err := rRows.Err(); err != nil {
			return err
		}

		ghRoleDef, _ := LookupPredefinedRole(RoleIDGitHubRepository)
		keepRepoBindingIDs := make(map[uuid.UUID]struct{})
		for _, rr := range legacyRepos {
			repoName := strings.TrimSpace(rr.repoName)
			if repoName == "" {
				continue
			}
			if rr.repoID == nil || *rr.repoID == "" {
				report.UnpinnedRepositories = append(report.UnpinnedRepositories, fmt.Sprintf("%s:%s", rr.teamSlug, repoName))
			}

			ts := rr.teamSlug
			existing, err := q.FindActiveAutomatedBinding(ctx, iamsql.FindActiveAutomatedBindingParams{
				Source:               string(BindingSourceLinkedRepository),
				SourceKey:            "team_repository",
				PrincipalKind:        string(PrincipalGitHubRepository),
				GithubRepositoryName: &repoName,
				RoleID:               RoleIDGitHubRepository,
				ScopeType:            string(ScopeTeam),
				ScopeTeamSlug:        &ts,
			})
			switch {
			case err == nil && existing.GithubRepositoryID != nil && rr.repoID != nil && *rr.repoID != "" && *existing.GithubRepositoryID != *rr.repoID:
				if _, err := q.RevokeBinding(ctx, iamsql.RevokeBindingParams{
					ID:                existing.ID,
					RevokedAt:         pgtype.Timestamptz{Time: now, Valid: true},
					RevokedByKind:     new(string(sys.Kind)),
					RevokedByIdentity: new(sys.Identity),
					RevokeReason:      new("linked repository ID changed"),
				}); err != nil {
					return err
				}
				report.RepoBindingsRevoked++
			case err == nil:
				keepRepoBindingIDs[existing.ID] = struct{}{}
				if existing.GithubRepositoryID == nil && rr.repoID != nil && *rr.repoID != "" {
					if _, uErr := tx.Exec(ctx, `UPDATE iam_bindings SET github_repository_id = $1, revision = revision + 1 WHERE id = $2`, *rr.repoID, existing.ID); uErr != nil {
						return uErr
					}
					report.RepoBindingsUpdated++
				}
				continue
			case !errors.Is(err, pgx.ErrNoRows):
				return err
			}

			created, err := q.CreateBinding(ctx, iamsql.CreateBindingParams{
				PrincipalKind:        string(PrincipalGitHubRepository),
				GithubRepositoryName: &repoName,
				GithubRepositoryID:   rr.repoID,
				RoleID:               RoleIDGitHubRepository,
				ScopeType:            string(ScopeTeam),
				ScopeTeamSlug:        &ts,
				SyncExternal:         false,
				GrantedPermissions:   grantablePermissions(&ghRoleDef, ScopeTeam),
				Source:               string(BindingSourceLinkedRepository),
				SourceKey:            "team_repository",
				IssuedByKind:         string(sys.Kind),
				IssuedByIdentity:     sys.Identity,
			})
			if err != nil {
				return err
			}
			keepRepoBindingIDs[created.ID] = struct{}{}
			report.RepoBindingsCreated++
		}

		staleRepoRows, err := tx.Query(ctx, `
			SELECT id FROM iam_bindings
			WHERE revoked_at IS NULL AND source = 'LINKED_REPOSITORY' AND source_key = 'team_repository'
			ORDER BY id ASC
		`)
		if err != nil {
			return err
		}
		var staleRepoIDs []uuid.UUID
		for staleRepoRows.Next() {
			var id uuid.UUID
			if err := staleRepoRows.Scan(&id); err != nil {
				staleRepoRows.Close()
				return err
			}
			if _, keep := keepRepoBindingIDs[id]; !keep {
				staleRepoIDs = append(staleRepoIDs, id)
			}
		}
		staleRepoRows.Close()
		if err := staleRepoRows.Err(); err != nil {
			return err
		}
		for _, id := range staleRepoIDs {
			reason := "unlinked from team_repositories"
			if _, err := q.RevokeBinding(ctx, iamsql.RevokeBindingParams{
				ID:                id,
				RevokedAt:         pgtype.Timestamptz{Time: now, Valid: true},
				RevokedByKind:     new(string(sys.Kind)),
				RevokedByIdentity: new(sys.Identity),
				RevokeReason:      &reason,
			}); err != nil {
				return err
			}
			report.RepoBindingsRevoked++
		}

		return nil
	})
	if err != nil {
		return nil, err
	}
	return report, nil
}
