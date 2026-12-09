package team

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindTeam iam.TargetKind = "Team"

	PermissionCreate        iam.Permission = "teams.create"
	PermissionUpdate        iam.Permission = "teams.update"
	PermissionDelete        iam.Permission = "teams.delete"
	PermissionMembersManage iam.Permission = "teams.members.manage"
)

func init() {
	iam.RegisterPermissions(
		TargetKindTeam,
		iam.Action(PermissionCreate, "Create a new team in the tenant.",
			iam.TenantOnly(),
			iam.HumanAndServiceAccount(),
			iam.GrantTo(iam.RoleIDTeamCreator),
			iam.LegacyAuthz("teams:create")),
		iam.Action(PermissionUpdate, "Update team metadata and team environment settings.",
			iam.OnEnv(),
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("teams:metadata:update")),
		iam.Action(PermissionDelete, "Request and confirm permanent deletion of a team.",
			iam.HumanOnly(),
			iam.LegacyAuthz("teams:delete")),
		iam.Action(PermissionMembersManage, "Manage team membership. Adding or removing ownership also requires authority to assign or remove Team administration.",
			iam.HumanAndServiceAccount(),
			iam.LegacyAuthz("teams:members:admin"),
			iam.Indirect("Modifies reconciled external Google, Entra ID, and GitHub group membership.")),
	)
}
