package logging

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindLogSink iam.TargetKind = "LogSink"

	PermissionCreate iam.Permission = "log_sinks.create"
	PermissionUpdate iam.Permission = "log_sinks.update"
)

func init() {
	iam.RegisterPermissions(
		TargetKindLogSink,
		iam.Action(PermissionCreate, "Create Cloud Logging sink resources.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository)),
		iam.Action(PermissionUpdate, "Update Cloud Logging sink resources.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository)),
	)

	iam.RegisterApplyResource("logging.cnrm.cloud.google.com/v1beta1", "LoggingLogSink", TargetKindLogSink, PermissionCreate, PermissionUpdate)
}
