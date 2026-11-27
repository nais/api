package usersync

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindUserSync iam.TargetKind = "UserSync"

	PermissionRead iam.Permission = "usersync.read"
)

func init() {
	iam.RegisterPermissions(
		TargetKindUserSync,
		iam.Action(PermissionRead, "Read directory user synchronization audit logs.",
			iam.TenantOnly(),
			iam.HumanAndServiceAccount()),
	)
}
