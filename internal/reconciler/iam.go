package reconciler

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindReconciler iam.TargetKind = "Reconciler"

	PermissionReadAdmin iam.Permission = "reconcilers.read_admin"
	PermissionManage    iam.Permission = "reconcilers.manage"
)

func init() {
	iam.RegisterPermissions(
		TargetKindReconciler,
		iam.Action(PermissionReadAdmin, "Read reconciler configuration status and errors.",
			iam.TenantOnly(),
			iam.HumanAndServiceAccount()),
		iam.Action(PermissionManage, "Configure, enable, and disable platform reconcilers.",
			iam.TenantOnly(),
			iam.HumanAndServiceAccount(),
			iam.Indirect("Controls external directory, cloud, and repository synchronization.")),
	)
}
