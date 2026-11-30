package serviceaccount

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindServiceAccount iam.TargetKind = "ServiceAccount"

	PermissionCreate                 iam.Permission = "service_accounts.create"
	PermissionUpdate                 iam.Permission = "service_accounts.update"
	PermissionDelete                 iam.Permission = "service_accounts.delete"
	PermissionTokensManage           iam.Permission = "service_accounts.tokens.manage"
	PermissionWorkloadBindingsManage iam.Permission = "service_accounts.workload_bindings.manage"
	PermissionRolesManage            iam.Permission = "service_accounts.roles.manage"
)

func init() {
	iam.RegisterPermissions(
		TargetKindServiceAccount,
		iam.Action(PermissionCreate, "Create tenant or team service accounts.",
			iam.HumanAndServiceAccount(),
			iam.GrantTo(iam.RoleIDServiceAccountOwner),
			iam.LegacyAuthz("service_accounts:create"),
			iam.Indirect("Creates machine principals.")),
		iam.Action(PermissionUpdate, "Update service account metadata.",
			iam.HumanAndServiceAccount(),
			iam.GrantTo(iam.RoleIDServiceAccountOwner),
			iam.LegacyAuthz("service_accounts:update")),
		iam.Action(PermissionDelete, "Delete service accounts.",
			iam.HumanAndServiceAccount(),
			iam.GrantTo(iam.RoleIDServiceAccountOwner),
			iam.LegacyAuthz("service_accounts:delete")),
		iam.Action(PermissionTokensManage, "Create, update, and delete static API tokens for service accounts.",
			iam.HumanAndServiceAccount(),
			iam.GrantTo(iam.RoleIDServiceAccountOwner),
			iam.LegacyAuthz("service_accounts:update"),
			iam.Indirect("Issues bearer tokens acting with all permissions of the target service account.")),
		iam.Action(PermissionWorkloadBindingsManage, "Bind and unbind workloads to authenticate as a service account via projected OIDC tokens.",
			iam.HumanAndServiceAccount(),
			iam.OnEnv(),
			iam.GrantTo(iam.RoleIDServiceAccountOwner),
			iam.LegacyAuthz("service_accounts:update"),
			iam.Indirect("Allows a cluster workload to authenticate as the bound service account.")),
		iam.Action(PermissionRolesManage, "Assign and revoke roles on a service account within delegatable limits.",
			iam.HumanAndServiceAccount(),
			iam.GrantTo(iam.RoleIDServiceAccountOwner),
			iam.LegacyAuthz("service_accounts:update"),
			iam.Indirect("Grants legacy roles to a service account subject to caller role assignment authority.")),
	)
}
