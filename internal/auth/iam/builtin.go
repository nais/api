package iam

const (
	PermissionIAMRolesCreate    Permission = "iam.roles.create"
	PermissionIAMRolesUpdate    Permission = "iam.roles.update"
	PermissionIAMRolesDelete    Permission = "iam.roles.delete"
	PermissionIAMBindingsRead   Permission = "iam.bindings.read"
	PermissionIAMBindingsManage Permission = "iam.bindings.manage"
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
			Indirect("Modifies custom role contents; cannot expand existing bindings beyond recorded delegation limits.")),
		Action(PermissionIAMRolesDelete, "Delete custom roles.",
			HumanAndServiceAccount(),
			LegacyAuthz("teams:members:admin")),
	)

	RegisterPermissions(
		TargetKindRoleBinding,
		Action(PermissionIAMBindingsRead, "Inspect active and historical role bindings, issuers, and delegation limits.",
			HumanAndServiceAccount(),
			LegacyAuthz("teams:members:admin")),
		Action(PermissionIAMBindingsManage, "Grant, renew, and revoke role bindings within delegatable limits.",
			HumanAndServiceAccount(),
			LegacyAuthz("teams:members:admin"),
			Indirect("Delegates permissions within caller's delegatable ceiling.")),
	)
}
