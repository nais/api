package deployment

import (
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/slug"
)

const (
	TargetKindDeployKey iam.TargetKind = "DeployKey"

	PermissionDeployKeyRead   iam.Permission = "deploy_keys.read"
	PermissionDeployKeyUpdate iam.Permission = "deploy_keys.update"
)

func DeployKeyCheck(permission iam.Permission, teamSlug slug.Slug) (iam.CheckRequest, error) {
	return iam.TeamTargetCheck(permission, teamSlug, TargetKindDeployKey, "deploy-key")
}

func init() {
	iam.RegisterPermissions(
		TargetKindDeployKey,
		iam.Action(PermissionDeployKeyRead, "Read a team's deployment key.",
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDDeployKeyViewer),
			iam.LegacyAuthz("deploy_key:read"),
			iam.Indirect("Reveals team deployment key usable to authenticate deployments via hookd.")),
		iam.Action(PermissionDeployKeyUpdate, "Rotate a team's deployment key.",
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDDeployKeyViewer),
			iam.LegacyAuthz("deploy_key:update"),
			iam.Indirect("Rotates and returns team deployment key.")),
	)
}
