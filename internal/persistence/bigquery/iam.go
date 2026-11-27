package bigquery

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindBigQueryTable iam.TargetKind = "BigQueryTable"

	PermissionCreate iam.Permission = "bigquery_tables.create"
	PermissionUpdate iam.Permission = "bigquery_tables.update"
)

func init() {
	iam.RegisterPermissions(
		TargetKindBigQueryTable,
		iam.Action(PermissionCreate, "Create BigQuery table resources.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository)),
		iam.Action(PermissionUpdate, "Update BigQuery table resources.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository)),
	)

	iam.RegisterApplyResource("bigquery.cnrm.cloud.google.com/v1beta1", "BigQueryTable", TargetKindBigQueryTable, PermissionCreate, PermissionUpdate)
}
