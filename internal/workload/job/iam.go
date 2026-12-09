package job

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindJob iam.TargetKind = "Job"

	PermissionCreate  iam.Permission = "jobs.create"
	PermissionUpdate  iam.Permission = "jobs.update"
	PermissionDelete  iam.Permission = "jobs.delete"
	PermissionTrigger iam.Permission = "jobs.trigger"
)

func init() {
	iam.RegisterPermissions(
		TargetKindJob,
		iam.Action(PermissionCreate, "Create jobs and batch runs.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.ApplyCompatibilityOnly(),
			iam.GrantTo(iam.RoleIDJobWriter)),
		iam.Action(PermissionUpdate, "Update job configuration, schedule, environment variables, and image.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository, iam.RoleIDJobWriter),
			iam.LegacyAuthz("jobs:update")),
		iam.Action(PermissionDelete, "Delete jobs and job runs.",
			iam.OnExistingResource(),
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDJobWriter),
			iam.LegacyAuthz("jobs:delete"),
			iam.WithOpenPolicy(iam.OpenPolicyRepoLockDeleteUnowned)),
		iam.Action(PermissionTrigger, "Trigger an immediate run of a job.",
			iam.OnExistingResource(),
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDJobWriter),
			iam.LegacyAuthz("jobs:update")),
	)

	iam.RegisterSharedApplyResource("batch/v1", "Job", TargetKindJob, PermissionCreate, PermissionUpdate)
	iam.RegisterSharedApplyResource("nais.io/v1", "Naisjob", TargetKindJob, PermissionCreate, PermissionUpdate)
	iam.RegisterSharedApplyResource("nais.io/v1alpha1", "Naisjob", TargetKindJob, PermissionCreate, PermissionUpdate)
}
