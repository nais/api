package iam

const (
	PermissionIAMRolesCreate       Permission = "iam.roles.create"
	PermissionIAMRolesUpdate       Permission = "iam.roles.update"
	PermissionIAMRolesDelete       Permission = "iam.roles.delete"
	PermissionIAMBindingsRead      Permission = "iam.bindings.read"
	PermissionIAMBindingsManage    Permission = "iam.bindings.manage"
	PermissionIAMGrantAdminsManage Permission = "iam.bindings.manage_admins"
)

func init() {
	RegisterPermissions(
		TargetKindRole,
		Action(PermissionIAMRolesCreate, "Create custom roles at tenant or team scope.",
			ForResourceCreation(),
			HumanAndServiceAccount(),
			LegacyAuthz("teams:members:admin"),
			Indirect("Defines reusable permission sets selectable within scope.")),
		Action(PermissionIAMRolesUpdate, "Update custom role metadata and permissions.",
			HumanAndServiceAccount(),
			LegacyAuthz("teams:members:admin"),
			Indirect("Changes the permissions of all active grants of this role; adding permissions also requires grant authority.")),
		Action(PermissionIAMRolesDelete, "Delete custom roles.",
			HumanAndServiceAccount(),
			LegacyAuthz("teams:members:admin")),
	)

	RegisterPermissions(
		TargetKindRoleBinding,
		Action(PermissionIAMBindingsRead, "View active and historical access grants. Signed-in users can view active team grants by default.",
			HumanAndServiceAccount(),
			GrantTo(RoleIDGrantAdmin),
			LegacyAuthz("teams:members:admin")),
		Action(PermissionIAMBindingsManage, "Add, update, and revoke ordinary role grants within scope.",
			HumanOnly(),
			GrantTo(RoleIDGrantAdmin),
			LegacyAuthz("teams:members:admin"),
			Indirect("Can grant any ordinary permission allowed at the binding's scope.")),
		Action(PermissionIAMGrantAdminsManage, "Add, update, and revoke grants of administration roles.",
			HumanOnly(),
			Indirect("Changes who is allowed to manage grants.")),
	)
}

func isGrantManagementPermission(permission Permission) bool {
	return permission == PermissionIAMBindingsManage || permission == PermissionIAMGrantAdminsManage
}
