package workload

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindWorkloadImage iam.TargetKind = "WorkloadImage"

	PermissionImageCreate iam.Permission = "workload_images.create"
)

func init() {
	iam.RegisterPermissions(
		TargetKindWorkloadImage,
		iam.Action(PermissionImageCreate, "Create workload image resources.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.ApplyCompatibilityOnly(),
			iam.GrantTo(iam.RoleIDApplicationWriter, iam.RoleIDJobWriter)),
	)

	iam.RegisterSharedApplyResource("nais.io/v1", "Image", TargetKindWorkloadImage, PermissionImageCreate, "")
}
