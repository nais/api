package opensearch

import (
	"context"

	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/team"
)

const (
	TargetKindOpenSearch iam.TargetKind = "OpenSearch"

	PermissionCreate            iam.Permission = "opensearches.create"
	PermissionUpdate            iam.Permission = "opensearches.update"
	PermissionDelete            iam.Permission = "opensearches.delete"
	PermissionCredentialsCreate iam.Permission = "opensearches.credentials.create"
	PermissionMaintenanceStart  iam.Permission = "opensearches.maintenance.start"
)

func init() {
	iam.RegisterPermissions(
		TargetKindOpenSearch,
		iam.Action(PermissionCreate, "Create OpenSearch instances.",
			iam.ForResourceCreation(),
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository, iam.RoleIDOpenSearchWriter),
			iam.LegacyAuthz("opensearches:create")),
		iam.Action(PermissionUpdate, "Update OpenSearch instances.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository, iam.RoleIDOpenSearchWriter),
			iam.LegacyAuthz("opensearches:update")),
		iam.Action(PermissionDelete, "Delete OpenSearch instances.",
			iam.OnExistingResource(),
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDOpenSearchWriter),
			iam.LegacyAuthz("opensearches:delete")),
		iam.Action(PermissionCredentialsCreate, "Issue temporary credentials for an OpenSearch instance.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("opensearch:credentials:create"),
			iam.Indirect("Issues temporary OpenSearch connection credentials.")),
		iam.Action(PermissionMaintenanceStart, "Start pending maintenance updates on an OpenSearch instance.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember),
			iam.LegacyAuthz("service_maintenance:update:start")),
	)

	iam.RegisterCreationTargets(TargetKindOpenSearch, func(ctx context.Context, teamSlug slug.Slug) ([]iam.CreationTarget, error) {
		return team.ResourceCreationTargets(ctx, teamSlug, fromContext(ctx).naisWatcher.EnvironmentNames(), map[string]string{})
	})
	iam.RegisterSharedApplyResource("aiven.io/v1alpha1", "OpenSearch", TargetKindOpenSearch, PermissionCreate, PermissionUpdate)
	iam.RegisterSharedApplyResource("nais.io/v1", "OpenSearch", TargetKindOpenSearch, PermissionCreate, PermissionUpdate)
}
