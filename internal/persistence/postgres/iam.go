package postgres

import (
	"context"

	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/team"
)

const (
	TargetKindPostgres       iam.TargetKind = "Postgres"
	TargetKindPostgresAccess iam.TargetKind = "PostgresAccess"
	TargetKindPostgresBackup iam.TargetKind = "PostgresBackup"

	PermissionCreate          iam.Permission = "postgres.create"
	PermissionUpdate          iam.Permission = "postgres.update"
	PermissionDelete          iam.Permission = "postgres.delete"
	PermissionAccessGrant     iam.Permission = "postgres.access.grant"
	PermissionBackupsRead     iam.Permission = "postgres.backups.read"
	PermissionBackupsCreate   iam.Permission = "postgres.backups.create"
	PermissionBackupsDelete   iam.Permission = "postgres.backups.delete"
	PermissionBackupsDownload iam.Permission = "postgres.backups.download"
)

func init() {
	iam.RegisterPermissions(
		TargetKindPostgres,
		iam.Action(PermissionCreate, "Create Postgres instances.",
			iam.ForResourceCreation(),
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository, iam.RoleIDPostgresWriter),
			iam.LegacyAuthz("postgres:create")),
		iam.Action(PermissionUpdate, "Update Postgres instances.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository, iam.RoleIDPostgresWriter),
			iam.LegacyAuthz("postgres:update")),
		iam.Action(PermissionDelete, "Delete Postgres instances.",
			iam.OnExistingResource(),
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDPostgresWriter),
			iam.LegacyAuthz("postgres:delete")),
	)

	iam.RegisterPermissions(
		TargetKindPostgresAccess,
		iam.Action(PermissionAccessGrant, "Request temporary personal credentials for a Postgres instance.",
			iam.TeamOnly(),
			iam.HumanOnly(),
			iam.OnEnv(),
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("postgres:access:grant"),
			iam.Indirect("Issues temporary database relay credentials for the caller."),
			iam.WithOpenPolicy(iam.OpenPolicySensitiveAdminAccess)),
	)

	iam.RegisterPermissions(
		TargetKindPostgresBackup,
		iam.Action(PermissionBackupsRead, "Read standalone Postgres backups and restore from them.",
			iam.TeamOnly(),
			iam.OnEnv(),
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("postgres:backups:read"),
			iam.WithOpenPolicy(iam.OpenPolicySensitiveAdminAccess)),
		iam.Action(PermissionBackupsCreate, "Request standalone Postgres backups.",
			iam.TeamOnly(),
			iam.OnEnv(),
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("postgres:backups:create"),
			iam.WithOpenPolicy(iam.OpenPolicySensitiveAdminAccess)),
		iam.Action(PermissionBackupsDelete, "Delete standalone Postgres backups.",
			iam.TeamOnly(),
			iam.OnEnv(),
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("postgres:backups:delete"),
			iam.WithOpenPolicy(iam.OpenPolicySensitiveAdminAccess)),
		iam.Action(PermissionBackupsDownload, "Download standalone Postgres backup archives.",
			iam.TeamOnly(),
			iam.OnEnv(),
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("postgres:backups:download"),
			iam.WithOpenPolicy(iam.OpenPolicySensitiveAdminAccess)),
	)

	iam.RegisterCreationTargets(TargetKindPostgres, func(ctx context.Context, teamSlug slug.Slug) ([]iam.CreationTarget, error) {
		return team.ResourceCreationTargets(ctx, teamSlug, fromContext(ctx).postgresWatcher.EnvironmentNames(), nil)
	})
	iam.RegisterSharedApplyResource("nais.io/v1", "Postgres", TargetKindPostgres, PermissionCreate, PermissionUpdate)
}

func AccessCheck(team slug.Slug, environment, database string) (iam.CheckRequest, error) {
	// The access permission exposes database coordinates, but not database labels.
	return iam.UnresolvedLabelsCheck(PermissionAccessGrant, team, environment, TargetKindPostgresAccess, database)
}
