package tunnel

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindTunnel iam.TargetKind = "Tunnel"

	PermissionCreate iam.Permission = "tunnels.create"
	PermissionDelete iam.Permission = "tunnels.delete"
)

func init() {
	iam.RegisterPermissions(
		TargetKindTunnel,
		iam.Action(PermissionCreate, "Create WireGuard tunnels.",
			iam.OnEnv(),
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("tunnels:create"),
			iam.Indirect("Opens authenticated tunnel connectivity to target endpoints.")),
		iam.Action(PermissionDelete, "Delete WireGuard tunnels.",
			iam.OnEnv(),
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("tunnels:create")),
	)
}
