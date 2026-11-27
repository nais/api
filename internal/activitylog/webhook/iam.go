package webhook

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindWebhook iam.TargetKind = "Webhook"

	PermissionRead   iam.Permission = "webhooks.read"
	PermissionCreate iam.Permission = "webhooks.create"
	PermissionUpdate iam.Permission = "webhooks.update"
	PermissionDelete iam.Permission = "webhooks.delete"
)

func init() {
	iam.RegisterPermissions(
		TargetKindWebhook,
		iam.Action(PermissionRead, "Read webhook subscriptions and delivery logs.",
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("webhooks:read")),
		iam.Action(PermissionCreate, "Create webhook subscriptions.",
			iam.LegacyAuthz("webhooks:create")),
		iam.Action(PermissionUpdate, "Update and test webhook subscriptions.",
			iam.LegacyAuthz("webhooks:update")),
		iam.Action(PermissionDelete, "Delete webhook subscriptions.",
			iam.LegacyAuthz("webhooks:delete")),
	)
}
