package kafkatopic

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindKafkaTopic iam.TargetKind = "KafkaTopic"

	PermissionCreate            iam.Permission = "kafka_topics.create"
	PermissionUpdate            iam.Permission = "kafka_topics.update"
	PermissionCredentialsCreate iam.Permission = "kafka_topics.credentials.create"
)

func init() {
	iam.RegisterPermissions(
		TargetKindKafkaTopic,
		iam.Action(PermissionCreate, "Create Kafka topics.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository)),
		iam.Action(PermissionUpdate, "Update Kafka topics.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository),
			iam.LegacyAuthz("kafka:update")),
		iam.Action(PermissionCredentialsCreate, "Issue temporary Kafka credentials.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("kafka:credentials:create"),
			iam.Indirect("Issues temporary Kafka TLS client credentials.")),
	)

	iam.RegisterApplyResource("kafka.nais.io/v1", "Topic", TargetKindKafkaTopic, PermissionCreate, PermissionUpdate)
}
