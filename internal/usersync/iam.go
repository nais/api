package usersync

import (
	"context"

	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/auth/iam"
)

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

func authorizeLogRead(ctx context.Context) error {
	_, err := iam.CheckOrLegacy(ctx, iam.TenantTargetCheck(PermissionRead), authz.RequireGlobalAdmin)
	return err
}
