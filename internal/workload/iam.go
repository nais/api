package workload

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindWorkloadImage iam.TargetKind = "WorkloadImage"

	PermissionImageCreate iam.Permission = "workload_images.create"
	PermissionImageUpdate iam.Permission = "workload_images.update"
)

func init() {
	iam.RegisterPermissions(
		TargetKindWorkloadImage,
		iam.Action(PermissionImageCreate, "Create workload image resources.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository, iam.RoleIDApplicationWriter, iam.RoleIDJobWriter)),
		iam.Action(PermissionImageUpdate, "Update workload image resources.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository, iam.RoleIDApplicationWriter, iam.RoleIDJobWriter)),
	)

	iam.RegisterApplyResource("nais.io/v1", "Image", TargetKindWorkloadImage, PermissionImageCreate, PermissionImageUpdate)
}
