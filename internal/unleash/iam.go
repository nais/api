package unleash

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindUnleash      iam.TargetKind = "Unleash"
	TargetKindUnleashToken iam.TargetKind = "UnleashToken"

	PermissionCreate       iam.Permission = "unleash.create"
	PermissionUpdate       iam.Permission = "unleash.update"
	PermissionDelete       iam.Permission = "unleash.delete"
	PermissionTokensCreate iam.Permission = "unleash_tokens.create"
	PermissionTokensUpdate iam.Permission = "unleash_tokens.update"
)

func init() {
	iam.RegisterPermissions(
		TargetKindUnleash,
		iam.Action(PermissionCreate, "Create Unleash instances for a team.",
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("unleash:create")),
		iam.Action(PermissionUpdate, "Update Unleash instances and allowed team access.",
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("unleash:update")),
		iam.Action(PermissionDelete, "Delete Unleash instances.",
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("unleash:delete")),
	)

	iam.RegisterPermissions(
		TargetKindUnleashToken,
		iam.Action(PermissionTokensCreate, "Create Unleash API token resources.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository),
			iam.Indirect("Provisions Unleash API tokens into cluster secrets.")),
		iam.Action(PermissionTokensUpdate, "Update Unleash API token resources.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository),
			iam.Indirect("Modifies Unleash API token provisioning.")),
	)

	iam.RegisterApplyResource("unleash.nais.io/v1", "ApiToken", TargetKindUnleashToken, PermissionTokensCreate, PermissionTokensUpdate,
		iam.ApplyIndirect("Triggers Bifrost/Unleash operator to issue Unleash API token secrets."))
}
