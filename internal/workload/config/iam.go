package config

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindConfig iam.TargetKind = "Config"

	PermissionCreate iam.Permission = "configs.create"
	PermissionUpdate iam.Permission = "configs.update"
	PermissionDelete iam.Permission = "configs.delete"
)

func init() {
	iam.RegisterPermissions(
		TargetKindConfig,
		iam.Action(PermissionCreate, "Create configuration resources.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository, iam.RoleIDConfigWriter),
			iam.LegacyAuthz("teams:configs:create")),
		iam.Action(PermissionUpdate, "Update configuration values and labels.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository, iam.RoleIDConfigWriter),
			iam.LegacyAuthz("teams:configs:update")),
		iam.Action(PermissionDelete, "Delete configuration resources.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDConfigWriter),
			iam.LegacyAuthz("teams:configs:delete")),
	)

	iam.RegisterSharedApplyResource("v1", "ConfigMap", TargetKindConfig, PermissionCreate, PermissionUpdate)
}
