package config

import (
	"context"

	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/team"
)

const (
	TargetKindConfig iam.TargetKind = "Config"

	PermissionCreate iam.Permission = "configs.create"
	PermissionUpdate iam.Permission = "configs.update"
	PermissionDelete iam.Permission = "configs.delete"
)

func init() {
	iam.RegisterPermissions(
		TargetKindConfig,
		iam.Action(PermissionCreate, "Create configuration resources.",
			iam.ForResourceCreation(),
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository, iam.RoleIDConfigWriter),
			iam.LegacyAuthz("teams:configs:create")),
		iam.Action(PermissionUpdate, "Update configuration values and labels.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository, iam.RoleIDConfigWriter),
			iam.LegacyAuthz("teams:configs:update")),
		iam.Action(PermissionDelete, "Delete configuration resources.",
			iam.OnExistingResource(),
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDConfigWriter),
			iam.LegacyAuthz("teams:configs:delete")),
	)

	iam.RegisterCreationTargets(TargetKindConfig, func(ctx context.Context, teamSlug slug.Slug) ([]iam.CreationTarget, error) {
		return team.ResourceCreationTargets(ctx, teamSlug, fromContext(ctx).Watcher().EnvironmentNames(), nil)
	})
	iam.RegisterSharedApplyResource("v1", "ConfigMap", TargetKindConfig, PermissionCreate, PermissionUpdate)
}
