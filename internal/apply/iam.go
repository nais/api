package apply

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindAivenResource         iam.TargetKind = "AivenResource"
	TargetKindAuthClient            iam.TargetKind = "AuthClient"
	TargetKindAutoscaler            iam.TargetKind = "Autoscaler"
	TargetKindPubSubTopic           iam.TargetKind = "PubSubTopic"
	TargetKindCloudIAMPolicy        iam.TargetKind = "CloudIAMPolicy"
	TargetKindAPIGateway            iam.TargetKind = "APIGateway"
	TargetKindStorageClaim          iam.TargetKind = "StorageClaim"
	TargetKindClusterServiceAccount iam.TargetKind = "ClusterServiceAccount"
	TargetKindClusterRBAC           iam.TargetKind = "ClusterRBAC"

	PermissionAivenResourcesCreate         iam.Permission = "aiven_resources.create"
	PermissionAivenResourcesUpdate         iam.Permission = "aiven_resources.update"
	PermissionAuthClientsCreate            iam.Permission = "auth_clients.create"
	PermissionAuthClientsUpdate            iam.Permission = "auth_clients.update"
	PermissionAutoscalersCreate            iam.Permission = "autoscalers.create"
	PermissionAutoscalersUpdate            iam.Permission = "autoscalers.update"
	PermissionPubSubTopicsCreate           iam.Permission = "pubsub_topics.create"
	PermissionPubSubTopicsUpdate           iam.Permission = "pubsub_topics.update"
	PermissionCloudIAMPoliciesCreate       iam.Permission = "cloud_iam_policies.create"
	PermissionCloudIAMPoliciesUpdate       iam.Permission = "cloud_iam_policies.update"
	PermissionAPIGatewaysCreate            iam.Permission = "api_gateways.create"
	PermissionAPIGatewaysUpdate            iam.Permission = "api_gateways.update"
	PermissionStorageClaimsCreate          iam.Permission = "storage_claims.create"
	PermissionStorageClaimsUpdate          iam.Permission = "storage_claims.update"
	PermissionClusterServiceAccountsCreate iam.Permission = "cluster_service_accounts.create"
	PermissionClusterServiceAccountsUpdate iam.Permission = "cluster_service_accounts.update"
	PermissionClusterRBACCreate            iam.Permission = "cluster_rbac.create"
	PermissionClusterRBACUpdate            iam.Permission = "cluster_rbac.update"
)

func init() {
	iam.RegisterPermissions(
		TargetKindAivenResource,
		iam.Action(PermissionAivenResourcesCreate, "Create Aiven application and service integration resources.",
			iam.OnEnv(), iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository),
			iam.Indirect("Provisions Aiven credentials and integrations in cluster.")),
		iam.Action(PermissionAivenResourcesUpdate, "Update Aiven application and service integration resources.",
			iam.OnEnv(), iam.OnLabels(), iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository),
			iam.Indirect("Modifies Aiven credentials and integrations in cluster.")),
	)
	iam.RegisterApplyResource("aiven.io/v1alpha1", "ServiceIntegration", TargetKindAivenResource, PermissionAivenResourcesCreate, PermissionAivenResourcesUpdate,
		iam.ApplyIndirect("Connects Aiven services across instances."))
	iam.RegisterApplyResource("aiven.nais.io/v1", "AivenApplication", TargetKindAivenResource, PermissionAivenResourcesCreate, PermissionAivenResourcesUpdate,
		iam.ApplyIndirect("Triggers Aivenerator to mint Aiven credentials into Kubernetes Secrets."))

	iam.RegisterPermissions(
		TargetKindAuthClient,
		iam.Action(PermissionAuthClientsCreate, "Create identity provider client resources (Entra ID).",
			iam.OnEnv(), iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository),
			iam.Indirect("Provisions OAuth2/OIDC client credentials in cluster.")),
		iam.Action(PermissionAuthClientsUpdate, "Update identity provider client resources (Entra ID).",
			iam.OnEnv(), iam.OnLabels(), iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository),
			iam.Indirect("Modifies OAuth2/OIDC client credentials in cluster.")),
	)
	iam.RegisterApplyResource("nais.io/v1", "AzureAdApplication", TargetKindAuthClient, PermissionAuthClientsCreate, PermissionAuthClientsUpdate,
		iam.ApplyIndirect("Triggers Azurerator to provision Entra ID credentials into Kubernetes Secrets."))

	iam.RegisterPermissions(
		TargetKindAutoscaler,
		iam.Action(PermissionAutoscalersCreate, "Create horizontal pod autoscalers.",
			iam.OnEnv(), iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository)),
		iam.Action(PermissionAutoscalersUpdate, "Update horizontal pod autoscalers.",
			iam.OnEnv(), iam.OnLabels(), iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository)),
	)
	iam.RegisterApplyResource("autoscaling/v2", "HorizontalPodAutoscaler", TargetKindAutoscaler, PermissionAutoscalersCreate, PermissionAutoscalersUpdate)

	iam.RegisterPermissions(
		TargetKindPubSubTopic,
		iam.Action(PermissionPubSubTopicsCreate, "Create Pub/Sub topic resources.",
			iam.OnEnv(), iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository)),
		iam.Action(PermissionPubSubTopicsUpdate, "Update Pub/Sub topic resources.",
			iam.OnEnv(), iam.OnLabels(), iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository)),
	)
	iam.RegisterApplyResource("pubsub.cnrm.cloud.google.com/v1beta1", "PubSubTopic", TargetKindPubSubTopic, PermissionPubSubTopicsCreate, PermissionPubSubTopicsUpdate)

	iam.RegisterPermissions(
		TargetKindCloudIAMPolicy,
		iam.Action(PermissionCloudIAMPoliciesCreate, "Create cloud IAM policy member bindings via Config Connector.",
			iam.OnEnv(), iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository),
			iam.Indirect("Grants cloud IAM permissions within the team's cloud project.")),
		iam.Action(PermissionCloudIAMPoliciesUpdate, "Update cloud IAM policy member bindings via Config Connector.",
			iam.OnEnv(), iam.OnLabels(), iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository),
			iam.Indirect("Modifies cloud IAM permissions within the team's cloud project.")),
	)
	iam.RegisterApplyResource("iam.cnrm.cloud.google.com/v1beta1", "IAMPolicyMember", TargetKindCloudIAMPolicy, PermissionCloudIAMPoliciesCreate, PermissionCloudIAMPoliciesUpdate,
		iam.ApplyIndirect("Grants GCP IAM bindings reconciled by Config Connector."))

	iam.RegisterPermissions(
		TargetKindAPIGateway,
		iam.Action(PermissionAPIGatewaysCreate, "Create KrakenD API gateway and endpoint resources.",
			iam.OnEnv(), iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository)),
		iam.Action(PermissionAPIGatewaysUpdate, "Update KrakenD API gateway and endpoint resources.",
			iam.OnEnv(), iam.OnLabels(), iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository)),
	)
	iam.RegisterApplyResource("krakend.nais.io/v1", "ApiEndpoints", TargetKindAPIGateway, PermissionAPIGatewaysCreate, PermissionAPIGatewaysUpdate)
	iam.RegisterApplyResource("krakend.nais.io/v1", "Krakend", TargetKindAPIGateway, PermissionAPIGatewaysCreate, PermissionAPIGatewaysUpdate)

	iam.RegisterPermissions(
		TargetKindStorageClaim,
		iam.Action(PermissionStorageClaimsCreate, "Create PersistentVolumeClaim resources.",
			iam.OnEnv(), iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository)),
		iam.Action(PermissionStorageClaimsUpdate, "Update PersistentVolumeClaim resources.",
			iam.OnEnv(), iam.OnLabels(), iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository)),
	)
	iam.RegisterApplyResource("v1", "PersistentVolumeClaim", TargetKindStorageClaim, PermissionStorageClaimsCreate, PermissionStorageClaimsUpdate)

	iam.RegisterPermissions(
		TargetKindClusterServiceAccount,
		iam.Action(PermissionClusterServiceAccountsCreate, "Create cluster ServiceAccount resources.",
			iam.OnEnv(), iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository),
			iam.Indirect("Creates cluster ServiceAccounts usable by workloads.")),
		iam.Action(PermissionClusterServiceAccountsUpdate, "Update cluster ServiceAccount resources.",
			iam.OnEnv(), iam.OnLabels(), iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository),
			iam.Indirect("Modifies cluster ServiceAccounts usable by workloads.")),
	)
	iam.RegisterApplyResource("v1", "ServiceAccount", TargetKindClusterServiceAccount, PermissionClusterServiceAccountsCreate, PermissionClusterServiceAccountsUpdate,
		iam.ApplyIndirect("Creates cluster ServiceAccounts usable by workloads."))

	iam.RegisterPermissions(
		TargetKindClusterRBAC,
		iam.Action(PermissionClusterRBACCreate, "Create Role, RoleBinding, ClusterRole, and ClusterRoleBinding resources.",
			iam.OnEnv(), iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository),
			iam.Indirect("Grants cluster RBAC permissions subject to team serviceuser ceiling."),
			iam.WithOpenPolicy(iam.OpenPolicyClusterScopedApplyTarget)),
		iam.Action(PermissionClusterRBACUpdate, "Update Role, RoleBinding, ClusterRole, and ClusterRoleBinding resources.",
			iam.OnEnv(), iam.OnLabels(), iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository),
			iam.Indirect("Modifies cluster RBAC permissions subject to team serviceuser ceiling."),
			iam.WithOpenPolicy(iam.OpenPolicyClusterScopedApplyTarget)),
	)
	iam.RegisterApplyResource("rbac.authorization.k8s.io/v1", "ClusterRole", TargetKindClusterRBAC, PermissionClusterRBACCreate, PermissionClusterRBACUpdate,
		iam.ClusterScopedK8s(),
		iam.ApplyIndirect("Defines cluster-wide RBAC rules if permitted by downstream serviceuser RBAC."),
		iam.ApplyOpenPolicy(iam.OpenPolicyClusterScopedApplyTarget))
	iam.RegisterApplyResource("rbac.authorization.k8s.io/v1", "ClusterRoleBinding", TargetKindClusterRBAC, PermissionClusterRBACCreate, PermissionClusterRBACUpdate,
		iam.ClusterScopedK8s(),
		iam.ApplyIndirect("Binds cluster-wide RBAC rules if permitted by downstream serviceuser RBAC."),
		iam.ApplyOpenPolicy(iam.OpenPolicyClusterScopedApplyTarget))
	iam.RegisterApplyResource("rbac.authorization.k8s.io/v1", "Role", TargetKindClusterRBAC, PermissionClusterRBACCreate, PermissionClusterRBACUpdate,
		iam.ApplyIndirect("Defines namespace RBAC rules within serviceuser ceiling."))
	iam.RegisterApplyResource("rbac.authorization.k8s.io/v1", "RoleBinding", TargetKindClusterRBAC, PermissionClusterRBACCreate, PermissionClusterRBACUpdate,
		iam.ApplyIndirect("Binds namespace RBAC rules within serviceuser ceiling."))
}
