package application

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindApplication iam.TargetKind = "Application"

	PermissionCreate  iam.Permission = "applications.create"
	PermissionUpdate  iam.Permission = "applications.update"
	PermissionDelete  iam.Permission = "applications.delete"
	PermissionRestart iam.Permission = "applications.restart"
)

func init() {
	iam.RegisterPermissions(
		TargetKindApplication,
		iam.Action(PermissionCreate, "Create applications.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.ApplyCompatibilityOnly(),
			iam.GrantTo(iam.RoleIDApplicationWriter)),
		iam.Action(PermissionUpdate, "Update application configuration, replicas, environment variables, and image.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository, iam.RoleIDApplicationWriter),
			iam.LegacyAuthz("applications:update")),
		iam.Action(PermissionDelete, "Delete applications.",
			iam.OnExistingResource(),
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDApplicationWriter),
			iam.LegacyAuthz("applications:delete"),
			iam.WithOpenPolicy(iam.OpenPolicyRepoLockDeleteUnowned)),
		iam.Action(PermissionRestart, "Restart running application instances.",
			iam.OnExistingResource(),
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDApplicationWriter),
			iam.LegacyAuthz("applications:update")),
	)

	iam.RegisterSharedApplyResource("nais.io/v1alpha1", "Application", TargetKindApplication, PermissionCreate, PermissionUpdate)
}
