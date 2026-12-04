package secret

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindSecret iam.TargetKind = "Secret"

	PermissionCreate     iam.Permission = "secrets.create"
	PermissionUpdate     iam.Permission = "secrets.update"
	PermissionDelete     iam.Permission = "secrets.delete"
	PermissionReadValues iam.Permission = "secrets.read_values"
)

func init() {
	iam.RegisterPermissions(
		TargetKindSecret,
		iam.Action(PermissionCreate, "Create secrets.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository, iam.RoleIDSecretWriter),
			iam.LegacyAuthz("teams:secrets:create")),
		iam.Action(PermissionUpdate, "Update secret values and labels.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository, iam.RoleIDSecretWriter),
			iam.LegacyAuthz("teams:secrets:update")),
		iam.Action(PermissionDelete, "Delete secrets.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDSecretWriter),
			iam.LegacyAuthz("teams:secrets:delete")),
		iam.Action(PermissionReadValues, "Read secret cleartext values with temporary elevation and audit reason.",
			iam.TeamOnly(),
			iam.HumanOnly(),
			iam.OnEnv(),
			iam.OnLabels(),
			iam.ExplicitRolesOnly(),
			iam.GrantTo(iam.RoleIDSecretValueViewer),
			iam.LegacyAuthz("teams:secrets:read-values"),
			iam.WithOpenPolicy(iam.OpenPolicySensitiveAdminAccess)),
	)

	iam.RegisterApplyResource("v1", "Secret", TargetKindSecret, PermissionCreate, PermissionUpdate)
}
