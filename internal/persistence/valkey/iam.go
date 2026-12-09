package valkey

import (
	"context"
	"slices"

	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/team"
)

const (
	TargetKindValkey iam.TargetKind = "Valkey"

	PermissionCreate            iam.Permission = "valkeys.create"
	PermissionUpdate            iam.Permission = "valkeys.update"
	PermissionDelete            iam.Permission = "valkeys.delete"
	PermissionCredentialsCreate iam.Permission = "valkeys.credentials.create"
	PermissionMaintenanceStart  iam.Permission = "valkeys.maintenance.start"
)

func init() {
	iam.RegisterPermissions(
		TargetKindValkey,
		iam.Action(PermissionCreate, "Create Valkey instances.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository, iam.RoleIDValkeyWriter),
			iam.LegacyAuthz("valkeys:create")),
		iam.Action(PermissionUpdate, "Update Valkey instances.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository, iam.RoleIDValkeyWriter),
			iam.LegacyAuthz("valkeys:update")),
		iam.Action(PermissionDelete, "Delete Valkey instances.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDValkeyWriter),
			iam.LegacyAuthz("valkeys:delete")),
		iam.Action(PermissionCredentialsCreate, "Issue temporary credentials for a Valkey instance.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("valkey:credentials:create"),
			iam.Indirect("Issues temporary Valkey connection credentials.")),
		iam.Action(PermissionMaintenanceStart, "Start pending maintenance updates on a Valkey instance.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("service_maintenance:update:start")),
	)

	iam.RegisterCreationAvailability(PermissionCreate, creationTargets)
	iam.RegisterSharedApplyResource("aiven.io/v1alpha1", "Valkey", TargetKindValkey, PermissionCreate, PermissionUpdate)
	iam.RegisterSharedApplyResource("nais.io/v1", "Valkey", TargetKindValkey, PermissionCreate, PermissionUpdate)
}

func creationTargets(ctx context.Context, teamSlug slug.Slug) ([]iam.CreationTarget, error) {
	supported := fromContext(ctx).naisWatcher.EnvironmentNames()
	if len(supported) == 0 {
		return nil, nil
	}
	environments, err := team.ListTeamEnvironments(ctx, teamSlug)
	if err != nil {
		return nil, err
	}
	var targets []iam.CreationTarget
	for _, env := range environments {
		if slices.Contains(supported, env.EnvironmentName) {
			// The Console creation form does not set user labels.
			targets = append(targets, iam.CreationTarget{Environment: env.EnvironmentName, Labels: map[string]string{}})
		}
	}
	return targets, nil
}
