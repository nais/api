package repository

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindRepository iam.TargetKind = "Repository"

	PermissionCreate iam.Permission = "repositories.create"
	PermissionDelete iam.Permission = "repositories.delete"
)

func init() {
	iam.RegisterPermissions(
		TargetKindRepository,
		iam.Action(PermissionCreate, "Link a GitHub repository to a team.",
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("repositories:create"),
			iam.Indirect("Authorizes GitHub Actions OIDC runs from the linked repository to act on the team.")),
		iam.Action(PermissionDelete, "Unlink a GitHub repository from a team.",
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("repositories:delete")),
	)
}
