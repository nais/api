package valkey

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindValkey iam.TargetKind = "Valkey"

	PermissionCreate            iam.Permission = "valkeys.create"
	PermissionUpdate            iam.Permission = "valkeys.update"
	PermissionDelete            iam.Permission = "valkeys.delete"
	PermissionCredentialsCreate iam.Permission = "valkeys.credentials.create"
	PermissionMaintenanceStart  iam.Permission = "valkeys.maintenance.start"
)

func init() {
	iam.RegisterPermissions(
		TargetKindValkey,
		iam.Action(PermissionCreate, "Create Valkey instances.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository),
			iam.LegacyAuthz("valkeys:create")),
		iam.Action(PermissionUpdate, "Update Valkey instances.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository),
			iam.LegacyAuthz("valkeys:update")),
		iam.Action(PermissionDelete, "Delete Valkey instances.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("valkeys:delete")),
		iam.Action(PermissionCredentialsCreate, "Issue temporary credentials for a Valkey instance.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("valkey:credentials:create"),
			iam.Indirect("Issues temporary Valkey connection credentials.")),
		iam.Action(PermissionMaintenanceStart, "Start pending maintenance updates on a Valkey instance.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("service_maintenance:update:start")),
	)

	iam.RegisterApplyResource("aiven.io/v1alpha1", "Valkey", TargetKindValkey, PermissionCreate, PermissionUpdate)
	iam.RegisterApplyResource("nais.io/v1", "Valkey", TargetKindValkey, PermissionCreate, PermissionUpdate)
}
