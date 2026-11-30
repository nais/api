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
			HumanAndServiceAccount(),
			LegacyAuthz("teams:members:admin"),
			Indirect("Defines reusable permission sets selectable within scope.")),
		Action(PermissionIAMRolesUpdate, "Update custom role metadata and permissions.",
			HumanAndServiceAccount(),
			LegacyAuthz("teams:members:admin"),
			Indirect("Modifies custom role contents; existing bindings cannot gain unapproved permissions.")),
		Action(PermissionIAMRolesDelete, "Delete custom roles.",
			HumanAndServiceAccount(),
			LegacyAuthz("teams:members:admin")),
	)

	RegisterPermissions(
		TargetKindRoleBinding,
		Action(PermissionIAMBindingsRead, "Inspect active and historical role bindings, issuers, and granted permissions.",
			HumanAndServiceAccount(),
			GrantTo(RoleIDGrantAdmin),
			LegacyAuthz("teams:members:admin")),
		Action(PermissionIAMBindingsManage, "Grant, renew, and revoke ordinary role bindings within scope.",
			HumanOnly(),
			GrantTo(RoleIDGrantAdmin),
			LegacyAuthz("teams:members:admin"),
			Indirect("Can grant any ordinary permission allowed at the binding's scope.")),
		Action(PermissionIAMGrantAdminsManage, "Assign, renew, and revoke grant administration roles.",
			HumanOnly(),
			Indirect("Changes who is allowed to manage grants.")),
	)
}

func isGrantManagementPermission(permission Permission) bool {
	return permission == PermissionIAMBindingsManage || permission == PermissionIAMGrantAdminsManage
}
