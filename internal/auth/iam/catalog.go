package iam

import (
	"slices"

	"github.com/nais/api/internal/apply"
)

type Transport string

const (
	TransportGraphQLQuery        Transport = "graphql_query"
	TransportGraphQLMutation     Transport = "graphql_mutation"
	TransportGraphQLSubscription Transport = "graphql_subscription"
	TransportGraphQLField        Transport = "graphql_field"
	TransportGraphQLNode         Transport = "graphql_node"
	TransportRESTApply           Transport = "rest_apply"
	TransportHTTP                Transport = "http"
	TransportInternalHTTP        Transport = "internal_http"
	TransportGRPC                Transport = "grpc"
)

type AccessClassification string

const (
	AccessPublic                AccessClassification = "PUBLIC"
	AccessInternalNetwork       AccessClassification = "INTERNAL_NETWORK"
	AccessAuthenticatedBaseline AccessClassification = "AUTHENTICATED_BASELINE_READ"
	AccessNodeDispatch          AccessClassification = "NODE_DISPATCH"
	AccessAuthorized            AccessClassification = "PERMISSION_REQUIRED"
)

type OperationEntry struct {
	Transport         Transport
	Operation         string
	PrincipalSource   PrincipalKind
	Classification    AccessClassification
	TargetKind        TargetKind
	TargetScope       ScopeType
	CurrentCheck      string
	Permissions       []Permission
	EnforcementPoint  string
	DownstreamClient  string
	TestFixture       string
	IntentionalChange string
	OpenPolicy        OpenPolicyDecision
}

type ApplyResourcePolicy struct {
	Resource         apply.AllowedResource
	TargetKind       TargetKind
	CreatePermission Permission
	UpdatePermission Permission
	ClusterScopedK8s bool
	IndirectPower    string
	OpenPolicy       OpenPolicyDecision
}

var applyResourcePolicies = []ApplyResourcePolicy{
	{
		Resource:         apply.AllowedResource{APIVersion: "aiven.io/v1alpha1", Kind: "OpenSearch"},
		TargetKind:       TargetKindOpenSearch,
		CreatePermission: PermissionOpenSearchesCreate,
		UpdatePermission: PermissionOpenSearchesUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "aiven.io/v1alpha1", Kind: "ServiceIntegration"},
		TargetKind:       TargetKindAivenResource,
		CreatePermission: PermissionAivenResourcesCreate,
		UpdatePermission: PermissionAivenResourcesUpdate,
		IndirectPower:    "Connects Aiven services across instances.",
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "aiven.io/v1alpha1", Kind: "Valkey"},
		TargetKind:       TargetKindValkey,
		CreatePermission: PermissionValkeysCreate,
		UpdatePermission: PermissionValkeysUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "aiven.nais.io/v1", Kind: "AivenApplication"},
		TargetKind:       TargetKindAivenResource,
		CreatePermission: PermissionAivenResourcesCreate,
		UpdatePermission: PermissionAivenResourcesUpdate,
		IndirectPower:    "Triggers Aivenerator to mint Aiven credentials into Kubernetes Secrets.",
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "autoscaling/v2", Kind: "HorizontalPodAutoscaler"},
		TargetKind:       TargetKindAutoscaler,
		CreatePermission: PermissionAutoscalersCreate,
		UpdatePermission: PermissionAutoscalersUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "batch/v1", Kind: "Job"},
		TargetKind:       TargetKindJob,
		CreatePermission: PermissionJobsCreate,
		UpdatePermission: PermissionJobsUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "bigquery.cnrm.cloud.google.com/v1beta1", Kind: "BigQueryTable"},
		TargetKind:       TargetKindBigQueryTable,
		CreatePermission: PermissionBigQueryTablesCreate,
		UpdatePermission: PermissionBigQueryTablesUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "iam.cnrm.cloud.google.com/v1beta1", Kind: "IAMPolicyMember"},
		TargetKind:       TargetKindCloudIAMPolicy,
		CreatePermission: PermissionCloudIAMPoliciesCreate,
		UpdatePermission: PermissionCloudIAMPoliciesUpdate,
		IndirectPower:    "Grants GCP IAM bindings reconciled by Config Connector.",
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "kafka.nais.io/v1", Kind: "Topic"},
		TargetKind:       TargetKindKafkaTopic,
		CreatePermission: PermissionKafkaTopicsCreate,
		UpdatePermission: PermissionKafkaTopicsUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "krakend.nais.io/v1", Kind: "ApiEndpoints"},
		TargetKind:       TargetKindAPIGateway,
		CreatePermission: PermissionAPIGatewaysCreate,
		UpdatePermission: PermissionAPIGatewaysUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "krakend.nais.io/v1", Kind: "Krakend"},
		TargetKind:       TargetKindAPIGateway,
		CreatePermission: PermissionAPIGatewaysCreate,
		UpdatePermission: PermissionAPIGatewaysUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "logging.cnrm.cloud.google.com/v1beta1", Kind: "LoggingLogSink"},
		TargetKind:       TargetKindLogSink,
		CreatePermission: PermissionLogSinksCreate,
		UpdatePermission: PermissionLogSinksUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "monitoring.coreos.com/v1", Kind: "Probe"},
		TargetKind:       TargetKindMonitoringRule,
		CreatePermission: PermissionMonitoringRulesCreate,
		UpdatePermission: PermissionMonitoringRulesUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "monitoring.coreos.com/v1", Kind: "PrometheusRule"},
		TargetKind:       TargetKindMonitoringRule,
		CreatePermission: PermissionMonitoringRulesCreate,
		UpdatePermission: PermissionMonitoringRulesUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "monitoring.coreos.com/v1", Kind: "ServiceMonitor"},
		TargetKind:       TargetKindMonitoringRule,
		CreatePermission: PermissionMonitoringRulesCreate,
		UpdatePermission: PermissionMonitoringRulesUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "monitoring.coreos.com/v1alpha1", Kind: "AlertmanagerConfig"},
		TargetKind:       TargetKindMonitoringRule,
		CreatePermission: PermissionMonitoringRulesCreate,
		UpdatePermission: PermissionMonitoringRulesUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "nais.io/v1", Kind: "AzureAdApplication"},
		TargetKind:       TargetKindAuthClient,
		CreatePermission: PermissionAuthClientsCreate,
		UpdatePermission: PermissionAuthClientsUpdate,
		IndirectPower:    "Triggers Azurerator to provision Entra ID credentials into Kubernetes Secrets.",
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "nais.io/v1", Kind: "Image"},
		TargetKind:       TargetKindWorkloadImage,
		CreatePermission: PermissionWorkloadImagesCreate,
		UpdatePermission: PermissionWorkloadImagesUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "nais.io/v1", Kind: "Naisjob"},
		TargetKind:       TargetKindJob,
		CreatePermission: PermissionJobsCreate,
		UpdatePermission: PermissionJobsUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "nais.io/v1", Kind: "OpenSearch"},
		TargetKind:       TargetKindOpenSearch,
		CreatePermission: PermissionOpenSearchesCreate,
		UpdatePermission: PermissionOpenSearchesUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "nais.io/v1", Kind: "Postgres"},
		TargetKind:       TargetKindPostgres,
		CreatePermission: PermissionPostgresCreate,
		UpdatePermission: PermissionPostgresUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "nais.io/v1", Kind: "Valkey"},
		TargetKind:       TargetKindValkey,
		CreatePermission: PermissionValkeysCreate,
		UpdatePermission: PermissionValkeysUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "nais.io/v1alpha1", Kind: "Alerts"},
		TargetKind:       TargetKindMonitoringRule,
		CreatePermission: PermissionMonitoringRulesCreate,
		UpdatePermission: PermissionMonitoringRulesUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "nais.io/v1alpha1", Kind: "Application"},
		TargetKind:       TargetKindApplication,
		CreatePermission: PermissionApplicationsCreate,
		UpdatePermission: PermissionApplicationsUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "nais.io/v1alpha1", Kind: "Naisjob"},
		TargetKind:       TargetKindJob,
		CreatePermission: PermissionJobsCreate,
		UpdatePermission: PermissionJobsUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "networking.k8s.io/v1", Kind: "Ingress"},
		TargetKind:       TargetKindNetworkResource,
		CreatePermission: PermissionNetworkResourcesCreate,
		UpdatePermission: PermissionNetworkResourcesUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"},
		TargetKind:       TargetKindNetworkResource,
		CreatePermission: PermissionNetworkResourcesCreate,
		UpdatePermission: PermissionNetworkResourcesUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "pubsub.cnrm.cloud.google.com/v1beta1", Kind: "PubSubTopic"},
		TargetKind:       TargetKindPubSubTopic,
		CreatePermission: PermissionPubSubTopicsCreate,
		UpdatePermission: PermissionPubSubTopicsUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRole"},
		TargetKind:       TargetKindClusterRBAC,
		CreatePermission: PermissionClusterRBACCreate,
		UpdatePermission: PermissionClusterRBACUpdate,
		ClusterScopedK8s: true,
		IndirectPower:    "Defines cluster-wide RBAC rules if permitted by downstream serviceuser RBAC.",
		OpenPolicy:       OpenPolicyClusterScopedApplyTarget,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRoleBinding"},
		TargetKind:       TargetKindClusterRBAC,
		CreatePermission: PermissionClusterRBACCreate,
		UpdatePermission: PermissionClusterRBACUpdate,
		ClusterScopedK8s: true,
		IndirectPower:    "Binds cluster-wide RBAC rules if permitted by downstream serviceuser RBAC.",
		OpenPolicy:       OpenPolicyClusterScopedApplyTarget,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "Role"},
		TargetKind:       TargetKindClusterRBAC,
		CreatePermission: PermissionClusterRBACCreate,
		UpdatePermission: PermissionClusterRBACUpdate,
		IndirectPower:    "Defines namespace RBAC rules within serviceuser ceiling.",
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "RoleBinding"},
		TargetKind:       TargetKindClusterRBAC,
		CreatePermission: PermissionClusterRBACCreate,
		UpdatePermission: PermissionClusterRBACUpdate,
		IndirectPower:    "Binds namespace RBAC rules within serviceuser ceiling.",
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "unleash.nais.io/v1", Kind: "ApiToken"},
		TargetKind:       TargetKindUnleashToken,
		CreatePermission: PermissionUnleashTokensCreate,
		UpdatePermission: PermissionUnleashTokensUpdate,
		IndirectPower:    "Triggers Bifrost/Unleash operator to issue Unleash API token secrets.",
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "v1", Kind: "ConfigMap"},
		TargetKind:       TargetKindConfig,
		CreatePermission: PermissionConfigsCreate,
		UpdatePermission: PermissionConfigsUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "v1", Kind: "Endpoints"},
		TargetKind:       TargetKindNetworkResource,
		CreatePermission: PermissionNetworkResourcesCreate,
		UpdatePermission: PermissionNetworkResourcesUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
		TargetKind:       TargetKindStorageClaim,
		CreatePermission: PermissionStorageClaimsCreate,
		UpdatePermission: PermissionStorageClaimsUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "v1", Kind: "Secret"},
		TargetKind:       TargetKindSecret,
		CreatePermission: PermissionSecretsCreate,
		UpdatePermission: PermissionSecretsUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "v1", Kind: "Service"},
		TargetKind:       TargetKindNetworkResource,
		CreatePermission: PermissionNetworkResourcesCreate,
		UpdatePermission: PermissionNetworkResourcesUpdate,
	},
	{
		Resource:         apply.AllowedResource{APIVersion: "v1", Kind: "ServiceAccount"},
		TargetKind:       TargetKindClusterServiceAccount,
		CreatePermission: PermissionClusterServiceAccountsCreate,
		UpdatePermission: PermissionClusterServiceAccountsUpdate,
		IndirectPower:    "Creates cluster ServiceAccounts usable by workloads.",
	},
}

var applyPolicyByResource = func() map[apply.AllowedResource]ApplyResourcePolicy {
	m := make(map[apply.AllowedResource]ApplyResourcePolicy, len(applyResourcePolicies))
	for _, p := range applyResourcePolicies {
		m[p.Resource] = p
	}
	return m
}()

func ApplyPolicies() []ApplyResourcePolicy {
	return slices.Clone(applyResourcePolicies)
}

func LookupApplyPolicy(apiVersion, kind string) (ApplyResourcePolicy, bool) {
	p, ok := applyPolicyByResource[apply.AllowedResource{APIVersion: apiVersion, Kind: kind}]
	return p, ok
}

type NodeCatalogEntry struct {
	Prefix            string
	TypeName          string
	Classification    AccessClassification
	TargetKind        TargetKind
	TargetScope       ScopeType
	CurrentCheck      string
	Permissions       []Permission
	EnforcementPoint  string
	IntentionalChange string
	OpenPolicy        OpenPolicyDecision
}

var nodeCatalog = []NodeCatalogEntry{
	{Prefix: "A", TypeName: "Application", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindApplication, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/workload/application/node.go"},
	{Prefix: "AL", TypeName: "ActivityLogEntry", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/activitylog/node.go"},
	{Prefix: "ALRT", TypeName: "Alert", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindMonitoringRule, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/alerts/node.go"},
	{Prefix: "AV", TypeName: "AvailableValues", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/environment/node.go"},
	{Prefix: "CFG", TypeName: "Config", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindConfig, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/workload/config/node.go"},
	{Prefix: "CIS", TypeName: "ContainerImageSbom", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindVulnerability, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/vulnerability/node.go"},
	{Prefix: "CVE", TypeName: "CVE", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindVulnerability, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/vulnerability/node.go"},
	{Prefix: "DI", TypeName: "Deployment", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/deployment/node.go"},
	{Prefix: "DK", TypeName: "DeploymentKey", Classification: AccessAuthorized, TargetKind: TargetKindDeployKey, TargetScope: ScopeTeam, CurrentCheck: "authz.CanReadDeployKey", Permissions: []Permission{PermissionDeployKeysRead}, EnforcementPoint: "internal/deployment/queries.go:getDeploymentKeyByIdent"},
	{Prefix: "DR", TypeName: "DeploymentResource", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/deployment/node.go"},
	{Prefix: "DS", TypeName: "DeploymentStatus", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/deployment/node.go"},
	{Prefix: "E", TypeName: "Environment", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/environment/node.go"},
	{Prefix: "F", TypeName: "Feature", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/feature/node.go"},
	{Prefix: "GR", TypeName: "Repository", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindRepository, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/github/repository/node.go"},
	{Prefix: "I", TypeName: "Issue", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/issue/node.go"},
	{Prefix: "IG", TypeName: "InstanceGroup", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindApplication, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/workload/instancegroup/node.go"},
	{Prefix: "IGEV", TypeName: "InstanceGroupEnvironmentVariable", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindApplication, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/workload/instancegroup/node.go"},
	{Prefix: "IMG", TypeName: "ContainerImage", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindWorkloadImage, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/workload/node.go"},
	{Prefix: "INS", TypeName: "ApplicationInstance", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindApplication, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/workload/application/node.go"},
	{Prefix: "J", TypeName: "Job", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindJob, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/workload/job/node.go"},
	{Prefix: "JR", TypeName: "JobRun", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindJob, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/workload/job/node.go"},
	{Prefix: "JRI", TypeName: "JobRunInstance", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindJob, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/workload/job/node.go"},
	{Prefix: "KE", TypeName: "KubernetesEvent", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/kubernetes/event/dataloader.go"},
	{Prefix: "LD", TypeName: "LogDestination", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/workload/logging/node.go"},
	{Prefix: "PA", TypeName: "PostgresAccess", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindPostgresAccess, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser (connection field checks CanGrantPostgresAccess + caller match)", EnforcementPoint: "internal/persistence/postgres/node.go"},
	{Prefix: "PB", TypeName: "Bucket", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/persistence/bucket/node.go"},
	{Prefix: "PBQ", TypeName: "BigQueryDataset", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindBigQueryTable, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/persistence/bigquery/node.go"},
	{Prefix: "PG", TypeName: "Postgres", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindPostgres, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/persistence/postgres/node.go"},
	{Prefix: "PGB", TypeName: "PostgresBackup", Classification: AccessAuthorized, TargetKind: TargetKindPostgresBackup, TargetScope: ScopeTeam, CurrentCheck: "authz.CanReadPostgresBackups (strict)", Permissions: []Permission{PermissionPostgresBackupsRead}, EnforcementPoint: "internal/persistence/postgres/backup.go:GetPostgresBackup", OpenPolicy: OpenPolicySensitiveAdminAccess},
	{Prefix: "PK", TypeName: "KafkaTopic", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindKafkaTopic, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/persistence/kafkatopic/node.go"},
	{Prefix: "POS", TypeName: "OpenSearch", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindOpenSearch, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/persistence/opensearch/node.go"},
	{Prefix: "PSD", TypeName: "SqlDatabase", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/persistence/sqlinstance/node.go"},
	{Prefix: "PSI", TypeName: "SqlInstance", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/persistence/sqlinstance/node.go"},
	{Prefix: "PVK", TypeName: "Valkey", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindValkey, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/persistence/valkey/node.go"},
	{Prefix: "REC", TypeName: "Reconciler", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindReconciler, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser (config and errors fields require admin)", EnforcementPoint: "internal/reconciler/node.go"},
	{Prefix: "RECE", TypeName: "ReconcilerError", Classification: AccessAuthorized, TargetKind: TargetKindReconciler, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser (inconsistent with Reconciler.errors admin check)", Permissions: []Permission{PermissionReconcilersReadAdmin}, EnforcementPoint: "internal/reconciler/node.go:getReconcilerErrorByIdent", IntentionalChange: "Align Node lookup with Reconciler.errors admin restriction."},
	{Prefix: "ROL", TypeName: "Role", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindRole, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/auth/authz/node.go", IntentionalChange: "Team-owned custom roles must restrict visibility to their owning team or tenant admins."},
	{Prefix: "SA", TypeName: "ServiceAccount", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindServiceAccount, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/serviceaccount/node.go"},
	{Prefix: "SAB", TypeName: "ServiceAccountWorkloadBinding", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindServiceAccount, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/serviceaccount/node.go"},
	{Prefix: "SAT", TypeName: "ServiceAccountToken", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindServiceAccount, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser (metadata only; secret never stored)", EnforcementPoint: "internal/serviceaccount/node.go"},
	{Prefix: "SEC", TypeName: "Secret", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindSecret, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser (metadata/keys only; values stripped in watcher)", EnforcementPoint: "internal/workload/secret/node.go"},
	{Prefix: "SO", TypeName: "AvailableValueOptions", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/environment/node.go"},
	{Prefix: "T", TypeName: "Team", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/team/node.go"},
	{Prefix: "TE", TypeName: "TeamEnvironment", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/team/node.go"},
	{Prefix: "TU", TypeName: "Tunnel", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTunnel, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/tunnel/node.go"},
	{Prefix: "U", TypeName: "User", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/user/node.go"},
	{Prefix: "UN", TypeName: "UnleashInstance", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindUnleash, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/unleash/node.go"},
	{Prefix: "USLE", TypeName: "UserSyncLogEntry", Classification: AccessAuthorized, TargetKind: TargetKindUserSync, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser (inconsistent with Query.userSyncLog admin check)", Permissions: []Permission{PermissionUserSyncRead}, EnforcementPoint: "internal/usersync/node.go:getByIdent", IntentionalChange: "Align Node lookup with Query.userSyncLog admin restriction."},
	{Prefix: "VAD", TypeName: "VulnerabilityAdvisory", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindVulnerability, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/v0s/node.go"},
	{Prefix: "VAS", TypeName: "VulnerabilitySuppression", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindVulnerability, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/v0s/node.go"},
	{Prefix: "VFI", TypeName: "VulnerabilityFinding", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindVulnerability, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/v0s/node.go"},
	{Prefix: "VUL", TypeName: "Vulnerability", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindVulnerability, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/vulnerability/node.go"},
	{Prefix: "WHD", TypeName: "WebhookDelivery", Classification: AccessAuthorized, TargetKind: TargetKindWebhook, TargetScope: ScopeTeam, CurrentCheck: "authz.CanReadWebhook via parent subscription", Permissions: []Permission{PermissionWebhooksRead}, EnforcementPoint: "internal/activitylog/webhook/queries.go:GetDelivery"},
	{Prefix: "WHS", TypeName: "WebhookSubscription", Classification: AccessAuthorized, TargetKind: TargetKindWebhook, TargetScope: ScopeTeam, CurrentCheck: "authz.CanReadWebhook", Permissions: []Permission{PermissionWebhooksRead}, EnforcementPoint: "internal/activitylog/webhook/queries.go:GetSubscription"},
	{Prefix: "WVS", TypeName: "WorkloadVulnerabilitySummary", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindVulnerability, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/vulnerability/node.go"},
	{Prefix: "WWV", TypeName: "WorkloadWithVulnerability", Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindVulnerability, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/vulnerability/node.go"},
}

func NodeCatalog() []NodeCatalogEntry {
	return slices.Clone(nodeCatalog)
}

var operationCatalog = []OperationEntry{
	// Public & authenticated HTTP routes
	{
		Transport:        TransportHTTP,
		Operation:        "GET /",
		PrincipalSource:  PrincipalUser,
		Classification:   AccessPublic,
		TargetKind:       TargetKindTenant,
		TargetScope:      ScopeTenant,
		CurrentCheck:     "none (GraphQL Playground HTML only; not exposed on external Ingress)",
		EnforcementPoint: "internal/cmd/api/http.go:newHTTPRouter",
		DownstreamClient: "none",
		TestFixture:      "internal/cmd/api/http_test.go",
	},
	{
		Transport:        TransportHTTP,
		Operation:        "GET /oauth2/login",
		PrincipalSource:  PrincipalUser,
		Classification:   AccessPublic,
		TargetKind:       TargetKindTenant,
		TargetScope:      ScopeTenant,
		CurrentCheck:     "unauthenticated OAuth2 login redirect",
		EnforcementPoint: "internal/cmd/api/http.go:newHTTPRouter",
		DownstreamClient: "OIDC IDP",
		TestFixture:      "internal/auth/authn/handler_test.go",
	},
	{
		Transport:        TransportHTTP,
		Operation:        "GET /oauth2/logout",
		PrincipalSource:  PrincipalUser,
		Classification:   AccessPublic,
		TargetKind:       TargetKindTenant,
		TargetScope:      ScopeTenant,
		CurrentCheck:     "unauthenticated OAuth2 logout/session cleanup",
		EnforcementPoint: "internal/cmd/api/http.go:newHTTPRouter",
		DownstreamClient: "DB sessions",
		TestFixture:      "internal/auth/authn/handler_test.go",
	},
	{
		Transport:        TransportHTTP,
		Operation:        "GET /oauth2/callback",
		PrincipalSource:  PrincipalUser,
		Classification:   AccessPublic,
		TargetKind:       TargetKindTenant,
		TargetScope:      ScopeTenant,
		CurrentCheck:     "OAuth2 state + code exchange",
		EnforcementPoint: "internal/cmd/api/http.go:newHTTPRouter",
		DownstreamClient: "OIDC IDP + DB sessions",
		TestFixture:      "internal/auth/authn/handler_integration_test.go",
	},
	{
		Transport:        TransportHTTP,
		Operation:        "POST /graphql",
		PrincipalSource:  PrincipalUser,
		Classification:   AccessAuthenticatedBaseline,
		TargetKind:       TargetKindTenant,
		TargetScope:      ScopeTenant,
		CurrentCheck:     "RequireAuthenticatedUser + per-resolver checks",
		EnforcementPoint: "internal/cmd/api/http.go:newHTTPRouter",
		DownstreamClient: "GraphQL handler",
		TestFixture:      "internal/cmd/api/http_test.go",
	},
	{
		Transport:        TransportHTTP,
		Operation:        "ANY /api/loki/*",
		PrincipalSource:  PrincipalUser,
		Classification:   AccessAuthenticatedBaseline,
		TargetKind:       TargetKindTenant,
		TargetScope:      ScopeTenant,
		CurrentCheck:     "RequireAuthenticatedUser + postgres.WithLogScope query scoping",
		EnforcementPoint: "internal/cmd/api/http.go:newHTTPRouter",
		DownstreamClient: "Loki querier proxy",
		TestFixture:      "internal/persistence/postgres/logs_test.go",
	},
	{
		Transport:         TransportHTTP,
		Operation:         "POST /api/v1/teams/{teamSlug}/environments/{environment}/apply",
		PrincipalSource:   PrincipalUser,
		Classification:    AccessAuthorized,
		TargetKind:        TargetKindTeam,
		TargetScope:       ScopeTeam,
		CurrentCheck:      "RequireAuthenticatedUser + authz.CanApplyKubernetesResource + IsAllowed",
		EnforcementPoint:  "internal/apply/apply.go:ServeHTTP",
		DownstreamClient:  "ClusterConfigMap.TeamClient (serviceuser-<team> impersonation)",
		TestFixture:       "integration_tests/apply.lua",
		IntentionalChange: "Replace coarse team-wide k8s_resources:apply check with per-item create/update permission and two-state CEL evaluation.",
	},

	// Internal HTTP observability/probe server (not in Service or Ingress)
	{
		Transport:        TransportInternalHTTP,
		Operation:        "GET /metrics",
		PrincipalSource:  PrincipalSystem,
		Classification:   AccessInternalNetwork,
		TargetKind:       TargetKindTenant,
		TargetScope:      ScopeTenant,
		CurrentCheck:     "internal listener + NetworkPolicy podmonitor",
		EnforcementPoint: "internal/cmd/api/internal_http.go:runInternalHTTPServer",
		DownstreamClient: "Prometheus registry",
	},
	{
		Transport:        TransportInternalHTTP,
		Operation:        "GET /healthz",
		PrincipalSource:  PrincipalSystem,
		Classification:   AccessInternalNetwork,
		TargetKind:       TargetKindTenant,
		TargetScope:      ScopeTenant,
		CurrentCheck:     "internal listener",
		EnforcementPoint: "internal/cmd/api/internal_http.go:runInternalHTTPServer",
		DownstreamClient: "none",
	},
	{
		Transport:        TransportInternalHTTP,
		Operation:        "GET /readyz",
		PrincipalSource:  PrincipalSystem,
		Classification:   AccessInternalNetwork,
		TargetKind:       TargetKindTenant,
		TargetScope:      ScopeTenant,
		CurrentCheck:     "internal listener",
		EnforcementPoint: "internal/cmd/api/internal_http.go:runInternalHTTPServer",
		DownstreamClient: "watcher readiness",
	},
	{
		Transport:        TransportInternalHTTP,
		Operation:        "ANY /pprof/*",
		PrincipalSource:  PrincipalSystem,
		Classification:   AccessInternalNetwork,
		TargetKind:       TargetKindTenant,
		TargetScope:      ScopeTenant,
		CurrentCheck:     "internal listener",
		EnforcementPoint: "internal/cmd/api/internal_http.go:runInternalHTTPServer",
		DownstreamClient: "Go runtime pprof",
	},

	// Internal gRPC services (ClusterIP port 3001, not on Ingress; NetworkPolicy restricts to nais-system)
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Users/Get", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcuser/server.go", DownstreamClient: "DB", TestFixture: "internal/grpc/grpcuser"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Users/List", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcuser/server.go", DownstreamClient: "DB", TestFixture: "internal/grpc/grpcuser"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Teams/ListAuthorizedRepositories", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindRepository, TargetScope: ScopeTeam, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcteam/server.go", DownstreamClient: "DB", TestFixture: "internal/grpc/grpcteam/server_test.go"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Teams/Get", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcteam/server.go", DownstreamClient: "DB", TestFixture: "internal/grpc/grpcteam/server_test.go"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Teams/Create", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindTeam, TargetScope: ScopeTenant, CurrentCheck: "nais-system NetworkPolicy + slug == nais-verification check", EnforcementPoint: "internal/grpc/grpcteam/server.go:Create", DownstreamClient: "DB", TestFixture: "internal/grpc/grpcteam/server_test.go"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Teams/List", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindTeam, TargetScope: ScopeTenant, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcteam/server.go", DownstreamClient: "DB", TestFixture: "internal/grpc/grpcteam/server_test.go"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Teams/ListForUserByEmail", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindTeam, TargetScope: ScopeTenant, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcteam/server.go", DownstreamClient: "DB", TestFixture: "internal/grpc/grpcteam/server_test.go", IntentionalChange: "Keep external sync queries scoped to full/unscoped team memberships; scoped bindings do not sync outside Nais API."},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Teams/Members", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcteam/server.go:Members", DownstreamClient: "DB", TestFixture: "internal/grpc/grpcteam/server_test.go", IntentionalChange: "Expose only unscoped full team members to external reconcilers so scoped bindings do not grant external Google/Entra/GitHub access."},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Teams/Environments", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcteam/server.go", DownstreamClient: "DB", TestFixture: "internal/grpc/grpcteam/server_test.go"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Teams/SetTeamExternalReferences", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcteam/server.go", DownstreamClient: "DB", TestFixture: "internal/grpc/grpcteam/server_test.go"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Teams/SetTeamEnvironmentExternalReferences", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcteam/server.go", DownstreamClient: "DB", TestFixture: "internal/grpc/grpcteam/server_test.go"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Teams/Delete", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "nais-system NetworkPolicy + delete_key_confirmed_at IS NOT NULL", EnforcementPoint: "internal/grpc/grpcteam/server.go", DownstreamClient: "DB", TestFixture: "internal/grpc/grpcteam/server_test.go"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Teams/IsRepositoryAuthorized", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindRepository, TargetScope: ScopeTeam, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcteam/server.go", DownstreamClient: "DB", TestFixture: "internal/grpc/grpcteam/server_test.go"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Reconcilers/Register", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindReconciler, TargetScope: ScopeTenant, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcreconciler/server.go", DownstreamClient: "DB"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Reconcilers/Get", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindReconciler, TargetScope: ScopeTenant, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcreconciler/server.go", DownstreamClient: "DB"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Reconcilers/List", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindReconciler, TargetScope: ScopeTenant, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcreconciler/server.go", DownstreamClient: "DB"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Reconcilers/Config", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindReconciler, TargetScope: ScopeTenant, CurrentCheck: "nais-system NetworkPolicy (includes secret config values for reconciler runtime)", EnforcementPoint: "internal/grpc/grpcreconciler/server.go", DownstreamClient: "DB"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Reconcilers/SetReconcilerErrorForTeam", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindReconciler, TargetScope: ScopeTeam, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcreconciler/server.go", DownstreamClient: "DB"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Reconcilers/RemoveReconcilerErrorForTeam", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindReconciler, TargetScope: ScopeTeam, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcreconciler/server.go", DownstreamClient: "DB"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Reconcilers/SuccessfulTeamSync", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindReconciler, TargetScope: ScopeTeam, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcreconciler/server.go", DownstreamClient: "DB"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Reconcilers/SaveState", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindReconciler, TargetScope: ScopeTeam, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcreconciler/server.go", DownstreamClient: "DB"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Reconcilers/State", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindReconciler, TargetScope: ScopeTeam, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcreconciler/server.go", DownstreamClient: "DB"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Reconcilers/DeleteState", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindReconciler, TargetScope: ScopeTeam, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcreconciler/server.go", DownstreamClient: "DB"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Databases/List", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindPostgres, TargetScope: ScopeTenant, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcdatabase/server.go", DownstreamClient: "watcher cache", TestFixture: "internal/grpc/grpcdatabase/server_test.go"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Workloads/ListImages", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindWorkloadImage, TargetScope: ScopeTenant, CurrentCheck: "nais-system NetworkPolicy (used by v0s)", EnforcementPoint: "internal/grpc/grpcworkload/server.go", DownstreamClient: "watcher cache", TestFixture: "internal/grpc/grpcworkload/server_test.go"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Deployments/CreateDeployment", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "nais-system NetworkPolicy (hookd ingests deployment metadata)", EnforcementPoint: "internal/grpc/grpcdeployment/server.go", DownstreamClient: "DB", TestFixture: "internal/grpc/grpcdeployment/server_test.go"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Deployments/CreateDeploymentK8sResource", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcdeployment/server.go", DownstreamClient: "DB", TestFixture: "internal/grpc/grpcdeployment/server_test.go"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.Deployments/CreateDeploymentStatus", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "nais-system NetworkPolicy", EnforcementPoint: "internal/grpc/grpcdeployment/server.go", DownstreamClient: "DB", TestFixture: "internal/grpc/grpcdeployment/server_test.go"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.ServiceAccounts/Create", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindServiceAccount, TargetScope: ScopeTenant, CurrentCheck: "nais-system NetworkPolicy (internal bootstrap/system SA provisioning)", EnforcementPoint: "internal/grpc/grpcserviceaccount/server.go", DownstreamClient: "DB"},
	{Transport: TransportGRPC, Operation: "nais.api.protobuf.ServiceAccounts/CreateToken", PrincipalSource: PrincipalSystem, Classification: AccessInternalNetwork, TargetKind: TargetKindServiceAccount, TargetScope: ScopeTenant, CurrentCheck: "nais-system NetworkPolicy (internal token issuance)", EnforcementPoint: "internal/grpc/grpcserviceaccount/server.go", DownstreamClient: "DB"},

	// GraphQL Query root fields
	{Transport: TransportGraphQLQuery, Operation: "activityLog", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/activitylog.resolvers.go:ActivityLog", DownstreamClient: "DB", TestFixture: "integration_tests/activitylog_filter.lua"},
	{Transport: TransportGraphQLQuery, Operation: "costMonthlySummary", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/cost.resolvers.go:CostMonthlySummary", DownstreamClient: "DB"},
	{Transport: TransportGraphQLQuery, Operation: "currentUnitPrices", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/price.resolvers.go:CurrentUnitPrices", DownstreamClient: "price client"},
	{Transport: TransportGraphQLQuery, Operation: "cve", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindVulnerability, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/vulnerability.resolvers.go:CVE", DownstreamClient: "v13s"},
	{Transport: TransportGraphQLQuery, Operation: "cves", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindVulnerability, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/vulnerability.resolvers.go:Cves", DownstreamClient: "v13s"},
	{Transport: TransportGraphQLQuery, Operation: "deployments", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTeam, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/deployment.resolvers.go:Deployments", DownstreamClient: "DB", TestFixture: "integration_tests/deployments.lua"},
	{Transport: TransportGraphQLQuery, Operation: "environment", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/environments.resolvers.go:Environment", DownstreamClient: "DB", TestFixture: "integration_tests/environments.lua"},
	{Transport: TransportGraphQLQuery, Operation: "environments", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/environments.resolvers.go:Environments", DownstreamClient: "DB", TestFixture: "integration_tests/environments.lua"},
	{Transport: TransportGraphQLQuery, Operation: "features", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/feature.resolvers.go:Features", DownstreamClient: "in-memory", TestFixture: "integration_tests/features.lua"},
	{Transport: TransportGraphQLQuery, Operation: "globalWebhooks", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindWebhook, TargetScope: ScopeTenant, CurrentCheck: "authz.RequireGlobalAdmin", Permissions: []Permission{PermissionWebhooksRead}, EnforcementPoint: "internal/graph/webhooks.resolvers.go:GlobalWebhooks", DownstreamClient: "DB"},
	{Transport: TransportGraphQLQuery, Operation: "imageVulnerabilityHistory", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindVulnerability, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/vulnerability.resolvers.go:ImageVulnerabilityHistory", DownstreamClient: "v13s"},
	{Transport: TransportGraphQLQuery, Operation: "issues", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTeam, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/issues.resolvers.go:Issues", DownstreamClient: "DB", TestFixture: "integration_tests/issues_for_team.lua"},
	{Transport: TransportGraphQLQuery, Operation: "me", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/users.resolvers.go:Me", DownstreamClient: "request actor"},
	{Transport: TransportGraphQLQuery, Operation: "node", PrincipalSource: PrincipalUser, Classification: AccessNodeDispatch, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "ident.GetByIdent per-type lookup", EnforcementPoint: "internal/graph/schema.resolvers.go:Node", DownstreamClient: "per-node lookup"},
	{Transport: TransportGraphQLQuery, Operation: "reconcilers", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindReconciler, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser (sensitive child fields gated)", EnforcementPoint: "internal/graph/reconcilers.resolvers.go:Reconcilers", DownstreamClient: "DB"},
	{Transport: TransportGraphQLQuery, Operation: "roles", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindRole, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/authz.resolvers.go:Roles", DownstreamClient: "DB", IntentionalChange: "Filter custom team roles by caller visibility."},
	{Transport: TransportGraphQLQuery, Operation: "search", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/search.resolvers.go:Search", DownstreamClient: "Bleve index"},
	{Transport: TransportGraphQLQuery, Operation: "serviceAccount", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindServiceAccount, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/serviceaccounts.resolvers.go:ServiceAccount", DownstreamClient: "DB"},
	{Transport: TransportGraphQLQuery, Operation: "serviceAccounts", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindServiceAccount, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/serviceaccounts.resolvers.go:ServiceAccounts", DownstreamClient: "DB"},
	{Transport: TransportGraphQLQuery, Operation: "team", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/teams.resolvers.go:Team", DownstreamClient: "DB"},
	{Transport: TransportGraphQLQuery, Operation: "teams", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTeam, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/teams.resolvers.go:Teams", DownstreamClient: "DB"},
	{Transport: TransportGraphQLQuery, Operation: "teamsUtilization", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTeam, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/utilization.resolvers.go:TeamsUtilization", DownstreamClient: "Prometheus"},
	{Transport: TransportGraphQLQuery, Operation: "unleashReleaseChannels", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindUnleash, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/unleash.resolvers.go:UnleashReleaseChannels", DownstreamClient: "Bifrost"},
	{Transport: TransportGraphQLQuery, Operation: "user", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/users.resolvers.go:User", DownstreamClient: "DB", TestFixture: "integration_tests/list_users.lua"},
	{Transport: TransportGraphQLQuery, Operation: "userSyncLog", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindUserSync, TargetScope: ScopeTenant, CurrentCheck: "authz.RequireGlobalAdmin", Permissions: []Permission{PermissionUserSyncRead}, EnforcementPoint: "internal/graph/usersync.resolvers.go:UserSyncLog", DownstreamClient: "DB"},
	{Transport: TransportGraphQLQuery, Operation: "users", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/users.resolvers.go:Users", DownstreamClient: "DB", TestFixture: "integration_tests/list_users.lua"},
	{Transport: TransportGraphQLQuery, Operation: "vulnerability", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindVulnerability, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/v0s.resolvers.go:Vulnerability", DownstreamClient: "v0s"},
	{Transport: TransportGraphQLQuery, Operation: "vulnerabilityFindings", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindVulnerability, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/v0s.resolvers.go:VulnerabilityFindings", DownstreamClient: "v0s"},
	{Transport: TransportGraphQLQuery, Operation: "vulnerabilityFixHistory", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindVulnerability, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/vulnerability.resolvers.go:VulnerabilityFixHistory", DownstreamClient: "v13s"},
	{Transport: TransportGraphQLQuery, Operation: "vulnerabilitySummaries", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindVulnerability, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/vulnerability.resolvers.go:VulnerabilitySummaries", DownstreamClient: "v13s"},
	{Transport: TransportGraphQLQuery, Operation: "vulnerabilitySummary", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindVulnerability, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/vulnerability.resolvers.go:VulnerabilitySummary", DownstreamClient: "v13s"},
	{Transport: TransportGraphQLQuery, Operation: "vulnerabilitySuppressions", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindVulnerability, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/v0s.resolvers.go:VulnerabilitySuppressions", DownstreamClient: "v0s"},
	{Transport: TransportGraphQLQuery, Operation: "webhookEventTypes", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindWebhook, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/webhooks.resolvers.go:WebhookEventTypes", DownstreamClient: "in-memory"},

	// GraphQL Subscription root fields
	{Transport: TransportGraphQLSubscription, Operation: "log", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindTenant, TargetScope: ScopeTenant, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/log.resolvers.go:Log", DownstreamClient: "Loki stream"},
	{Transport: TransportGraphQLSubscription, Operation: "workloadLog", PrincipalSource: PrincipalUser, Classification: AccessAuthenticatedBaseline, TargetKind: TargetKindApplication, TargetScope: ScopeTeam, CurrentCheck: "RequireAuthenticatedUser", EnforcementPoint: "internal/graph/podlog.resolvers.go:WorkloadLog", DownstreamClient: "K8s pod logs"},

	// Sensitive nested GraphQL fields
	{Transport: TransportGraphQLField, Operation: "Team.deploymentKey", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindDeployKey, TargetScope: ScopeTeam, CurrentCheck: "authz.CanReadDeployKey", Permissions: []Permission{PermissionDeployKeysRead}, EnforcementPoint: "internal/graph/deployment.resolvers.go:DeploymentKey", DownstreamClient: "hookd", TestFixture: "integration_tests/deploy_key.lua"},
	{Transport: TransportGraphQLField, Operation: "Team.deleteKey", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "authz.CanDeleteTeam", Permissions: []Permission{PermissionTeamsDelete}, EnforcementPoint: "internal/graph/teams.resolvers.go:DeleteKey", DownstreamClient: "DB", TestFixture: "integration_tests/confirm_team_deletion.lua"},
	{Transport: TransportGraphQLField, Operation: "Team.webhooks", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindWebhook, TargetScope: ScopeTeam, CurrentCheck: "authz.CanReadWebhook", Permissions: []Permission{PermissionWebhooksRead}, EnforcementPoint: "internal/activitylog/webhook/queries.go:ListForTeam", DownstreamClient: "DB"},
	{Transport: TransportGraphQLField, Operation: "Team.postgresBackups", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindPostgresBackup, TargetScope: ScopeTeam, CurrentCheck: "authz.CanReadPostgresBackups (strict)", Permissions: []Permission{PermissionPostgresBackupsRead}, EnforcementPoint: "internal/persistence/postgres/backup.go:ListPostgresBackupsForTeam", DownstreamClient: "watcher cache", TestFixture: "integration_tests/postgres_backups.lua", OpenPolicy: OpenPolicySensitiveAdminAccess},
	{Transport: TransportGraphQLField, Operation: "TeamEnvironment.postgresBackup", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindPostgresBackup, TargetScope: ScopeTeam, CurrentCheck: "authz.CanReadPostgresBackups (strict)", Permissions: []Permission{PermissionPostgresBackupsRead}, EnforcementPoint: "internal/persistence/postgres/backup.go:GetPostgresBackup", DownstreamClient: "watcher cache", TestFixture: "integration_tests/postgres_backups.lua", OpenPolicy: OpenPolicySensitiveAdminAccess},
	{Transport: TransportGraphQLField, Operation: "Postgres.backups", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindPostgresBackup, TargetScope: ScopeTeam, CurrentCheck: "authz.CanReadPostgresBackups (strict)", Permissions: []Permission{PermissionPostgresBackupsRead}, EnforcementPoint: "internal/persistence/postgres/backup.go:ListPostgresBackupsForPostgres", DownstreamClient: "watcher cache", TestFixture: "integration_tests/postgres_backups.lua", OpenPolicy: OpenPolicySensitiveAdminAccess},
	{Transport: TransportGraphQLField, Operation: "PostgresAccess.connection", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindPostgresAccess, TargetScope: ScopeTeam, CurrentCheck: "authz.CanGrantPostgresAccess (strict) + caller identity == spec.username", Permissions: []Permission{PermissionPostgresAccessGrant}, EnforcementPoint: "internal/persistence/postgres/queries.go:PostgresAccessConnection", DownstreamClient: "SystemAuthenticatedClient", TestFixture: "integration_tests/create_postgres_access.lua", OpenPolicy: OpenPolicySensitiveAdminAccess},
	{Transport: TransportGraphQLField, Operation: "Reconciler.config", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindReconciler, TargetScope: ScopeTenant, CurrentCheck: "authz.RequireGlobalAdmin", Permissions: []Permission{PermissionReconcilersReadAdmin}, EnforcementPoint: "internal/graph/reconcilers.resolvers.go:Config", DownstreamClient: "DB"},
	{Transport: TransportGraphQLField, Operation: "Reconciler.errors", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindReconciler, TargetScope: ScopeTenant, CurrentCheck: "authz.RequireGlobalAdmin", Permissions: []Permission{PermissionReconcilersReadAdmin}, EnforcementPoint: "internal/graph/reconcilers.resolvers.go:Errors", DownstreamClient: "DB"},

	// GraphQL Mutation root fields
	{Transport: TransportGraphQLMutation, Operation: "addConfigValue", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindConfig, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateConfigs", Permissions: []Permission{PermissionConfigsUpdate}, EnforcementPoint: "internal/graph/config.resolvers.go:AddConfigValue", DownstreamClient: "ImpersonatedClient", TestFixture: "integration_tests/configs.lua"},
	{Transport: TransportGraphQLMutation, Operation: "addRepositoryToTeam", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindRepository, TargetScope: ScopeTeam, CurrentCheck: "authz.CanCreateRepositories", Permissions: []Permission{PermissionRepositoriesCreate}, EnforcementPoint: "internal/graph/repository.resolvers.go:AddRepositoryToTeam", DownstreamClient: "DB"},
	{Transport: TransportGraphQLMutation, Operation: "addSecretValue", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindSecret, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateSecrets", Permissions: []Permission{PermissionSecretsUpdate}, EnforcementPoint: "internal/graph/secret.resolvers.go:AddSecretValue", DownstreamClient: "SystemAuthenticatedClient"},
	{Transport: TransportGraphQLMutation, Operation: "addTeamMember", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "authz.CanManageTeamMembers", Permissions: []Permission{PermissionTeamsMembersManage}, EnforcementPoint: "internal/graph/teams.resolvers.go:AddTeamMember", DownstreamClient: "DB", TestFixture: "integration_tests/manage_team_members.lua"},
	{Transport: TransportGraphQLMutation, Operation: "addWorkloadToServiceAccount", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindServiceAccount, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateServiceAccounts", Permissions: []Permission{PermissionServiceAccountsWorkloadBindingsManage}, EnforcementPoint: "internal/serviceaccount/binding_queries.go:AddWorkloadBinding", DownstreamClient: "DB", IntentionalChange: "Separate workload-binding permission from metadata updates; backfilled from service_accounts:update."},
	{Transport: TransportGraphQLMutation, Operation: "allowTeamAccessToUnleash", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindUnleash, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateUnleash", Permissions: []Permission{PermissionUnleashUpdate}, EnforcementPoint: "internal/graph/unleash.resolvers.go:AllowTeamAccessToUnleash", DownstreamClient: "Bifrost / management K8s"},
	{Transport: TransportGraphQLMutation, Operation: "assignRoleToServiceAccount", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindServiceAccount, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateServiceAccounts + authz.CanAssignRole", Permissions: []Permission{PermissionServiceAccountsRolesManage}, EnforcementPoint: "internal/serviceaccount/queries.go:AssignRole", DownstreamClient: "DB", IntentionalChange: "Enforce per-permission delegation ceilings instead of flat authorization-name subset check."},
	{Transport: TransportGraphQLMutation, Operation: "changeDeploymentKey", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindDeployKey, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateDeployKey", Permissions: []Permission{PermissionDeployKeysUpdate}, EnforcementPoint: "internal/graph/deployment.resolvers.go:ChangeDeploymentKey", DownstreamClient: "hookd", TestFixture: "integration_tests/deploy_key.lua"},
	{Transport: TransportGraphQLMutation, Operation: "configureReconciler", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindReconciler, TargetScope: ScopeTenant, CurrentCheck: "authz.RequireGlobalAdmin", Permissions: []Permission{PermissionReconcilersManage}, EnforcementPoint: "internal/graph/reconcilers.resolvers.go:ConfigureReconciler", DownstreamClient: "DB"},
	{Transport: TransportGraphQLMutation, Operation: "confirmTeamDeletion", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "authz.CanDeleteTeam (human only + second user check)", Permissions: []Permission{PermissionTeamsDelete}, EnforcementPoint: "internal/graph/teams.resolvers.go:ConfirmTeamDeletion", DownstreamClient: "DB", TestFixture: "integration_tests/confirm_team_deletion.lua"},
	{Transport: TransportGraphQLMutation, Operation: "createConfig", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindConfig, TargetScope: ScopeTeam, CurrentCheck: "authz.CanCreateConfigs", Permissions: []Permission{PermissionConfigsCreate}, EnforcementPoint: "internal/graph/config.resolvers.go:CreateConfig", DownstreamClient: "ImpersonatedClient", TestFixture: "integration_tests/configs.lua"},
	{Transport: TransportGraphQLMutation, Operation: "createKafkaCredentials", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindKafkaTopic, TargetScope: ScopeTeam, CurrentCheck: "authz.CanCreateKafkaCredentials", Permissions: []Permission{PermissionKafkaTopicsCredentialsCreate}, EnforcementPoint: "internal/graph/kafka.resolvers.go:CreateKafkaCredentials", DownstreamClient: "ImpersonatedClient", TestFixture: "integration_tests/aiven_credentials.lua"},
	{Transport: TransportGraphQLMutation, Operation: "createOpenSearch", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindOpenSearch, TargetScope: ScopeTeam, CurrentCheck: "authz.CanCreateOpenSearch", Permissions: []Permission{PermissionOpenSearchesCreate}, EnforcementPoint: "internal/graph/opensearch.resolvers.go:CreateOpenSearch", DownstreamClient: "SystemAuthenticatedClient", TestFixture: "integration_tests/opensearch_crud.lua"},
	{Transport: TransportGraphQLMutation, Operation: "createOpenSearchCredentials", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindOpenSearch, TargetScope: ScopeTeam, CurrentCheck: "authz.CanCreateOpenSearchCredentials", Permissions: []Permission{PermissionOpenSearchesCredentialsCreate}, EnforcementPoint: "internal/graph/opensearch.resolvers.go:CreateOpenSearchCredentials", DownstreamClient: "ImpersonatedClient", TestFixture: "integration_tests/aiven_credentials.lua"},
	{Transport: TransportGraphQLMutation, Operation: "createPostgres", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindPostgres, TargetScope: ScopeTeam, CurrentCheck: "authz.CanCreatePostgres (+ CanReadPostgresBackups on restore)", Permissions: []Permission{PermissionPostgresCreate, PermissionPostgresBackupsRead}, EnforcementPoint: "internal/graph/postgres.resolvers.go:CreatePostgres", DownstreamClient: "SystemAuthenticatedClient", TestFixture: "integration_tests/postgres_crud.lua"},
	{Transport: TransportGraphQLMutation, Operation: "createPostgresAccess", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindPostgresAccess, TargetScope: ScopeTeam, CurrentCheck: "authz.CanGrantPostgresAccess (strict, human only)", Permissions: []Permission{PermissionPostgresAccessGrant}, EnforcementPoint: "internal/graph/postgres.resolvers.go:CreatePostgresAccess", DownstreamClient: "SystemAuthenticatedClient", TestFixture: "integration_tests/create_postgres_access.lua", OpenPolicy: OpenPolicySensitiveAdminAccess},
	{Transport: TransportGraphQLMutation, Operation: "createPostgresBackup", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindPostgresBackup, TargetScope: ScopeTeam, CurrentCheck: "authz.CanCreatePostgresBackup (strict)", Permissions: []Permission{PermissionPostgresBackupsCreate}, EnforcementPoint: "internal/persistence/postgres/backup.go:CreatePostgresBackup", DownstreamClient: "SystemAuthenticatedClient", TestFixture: "integration_tests/postgres_backups.lua", OpenPolicy: OpenPolicySensitiveAdminAccess},
	{Transport: TransportGraphQLMutation, Operation: "createSecret", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindSecret, TargetScope: ScopeTeam, CurrentCheck: "authz.CanCreateSecrets", Permissions: []Permission{PermissionSecretsCreate}, EnforcementPoint: "internal/graph/secret.resolvers.go:CreateSecret", DownstreamClient: "SystemAuthenticatedClient"},
	{Transport: TransportGraphQLMutation, Operation: "createServiceAccount", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindServiceAccount, TargetScope: ScopeTeam, CurrentCheck: "authz.CanCreateServiceAccounts", Permissions: []Permission{PermissionServiceAccountsCreate}, EnforcementPoint: "internal/serviceaccount/queries.go:Create", DownstreamClient: "DB"},
	{Transport: TransportGraphQLMutation, Operation: "createServiceAccountToken", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindServiceAccount, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateServiceAccounts", Permissions: []Permission{PermissionServiceAccountsTokensManage}, EnforcementPoint: "internal/serviceaccount/queries.go:CreateToken", DownstreamClient: "DB", IntentionalChange: "Separate token-issuing permission from metadata updates; backfilled from service_accounts:update."},
	{Transport: TransportGraphQLMutation, Operation: "createTeam", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindTeam, TargetScope: ScopeTenant, CurrentCheck: "authz.CanCreateTeam", Permissions: []Permission{PermissionTeamsCreate}, EnforcementPoint: "internal/graph/teams.resolvers.go:CreateTeam", DownstreamClient: "DB", TestFixture: "integration_tests/create_team.lua"},
	{Transport: TransportGraphQLMutation, Operation: "createTunnel", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindTunnel, TargetScope: ScopeTeam, CurrentCheck: "authz.CanCreateTunnel", Permissions: []Permission{PermissionTunnelsCreate}, EnforcementPoint: "internal/tunnel/queries.go:Create", DownstreamClient: "ImpersonatedClient"},
	{Transport: TransportGraphQLMutation, Operation: "createUnleashForTeam", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindUnleash, TargetScope: ScopeTeam, CurrentCheck: "authz.CanCreateUnleash", Permissions: []Permission{PermissionUnleashCreate}, EnforcementPoint: "internal/graph/unleash.resolvers.go:CreateUnleashForTeam", DownstreamClient: "Bifrost / management K8s"},
	{Transport: TransportGraphQLMutation, Operation: "createValkey", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindValkey, TargetScope: ScopeTeam, CurrentCheck: "authz.CanCreateValkey", Permissions: []Permission{PermissionValkeysCreate}, EnforcementPoint: "internal/graph/valkey.resolvers.go:CreateValkey", DownstreamClient: "SystemAuthenticatedClient"},
	{Transport: TransportGraphQLMutation, Operation: "createValkeyCredentials", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindValkey, TargetScope: ScopeTeam, CurrentCheck: "authz.CanCreateValkeyCredentials", Permissions: []Permission{PermissionValkeysCredentialsCreate}, EnforcementPoint: "internal/graph/valkey.resolvers.go:CreateValkeyCredentials", DownstreamClient: "ImpersonatedClient", TestFixture: "integration_tests/aiven_credentials.lua"},
	{Transport: TransportGraphQLMutation, Operation: "createWebhook", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindWebhook, TargetScope: ScopeTeam, CurrentCheck: "authz.CanCreateWebhook (global requires admin)", Permissions: []Permission{PermissionWebhooksCreate}, EnforcementPoint: "internal/activitylog/webhook/queries.go:Create", DownstreamClient: "DB"},
	{Transport: TransportGraphQLMutation, Operation: "deleteApplication", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindApplication, TargetScope: ScopeTeam, CurrentCheck: "authz.CanDeleteApplications", Permissions: []Permission{PermissionApplicationsDelete}, EnforcementPoint: "internal/graph/applications.resolvers.go:DeleteApplication", DownstreamClient: "ImpersonatedClient", TestFixture: "integration_tests/delete_application.lua", OpenPolicy: OpenPolicyRepoLockDeleteUnowned},
	{Transport: TransportGraphQLMutation, Operation: "deleteConfig", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindConfig, TargetScope: ScopeTeam, CurrentCheck: "authz.CanDeleteConfigs", Permissions: []Permission{PermissionConfigsDelete}, EnforcementPoint: "internal/graph/config.resolvers.go:DeleteConfig", DownstreamClient: "ImpersonatedClient", TestFixture: "integration_tests/configs.lua"},
	{Transport: TransportGraphQLMutation, Operation: "deleteJob", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindJob, TargetScope: ScopeTeam, CurrentCheck: "authz.CanDeleteJobs", Permissions: []Permission{PermissionJobsDelete}, EnforcementPoint: "internal/graph/jobs.resolvers.go:DeleteJob", DownstreamClient: "ImpersonatedClient", TestFixture: "integration_tests/delete_job.lua", OpenPolicy: OpenPolicyRepoLockDeleteUnowned},
	{Transport: TransportGraphQLMutation, Operation: "deleteJobRun", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindJob, TargetScope: ScopeTeam, CurrentCheck: "authz.CanDeleteJobs", Permissions: []Permission{PermissionJobsDelete}, EnforcementPoint: "internal/graph/jobs.resolvers.go:DeleteJobRun", DownstreamClient: "ImpersonatedClient"},
	{Transport: TransportGraphQLMutation, Operation: "deleteOpenSearch", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindOpenSearch, TargetScope: ScopeTeam, CurrentCheck: "authz.CanDeleteOpenSearch", Permissions: []Permission{PermissionOpenSearchesDelete}, EnforcementPoint: "internal/graph/opensearch.resolvers.go:DeleteOpenSearch", DownstreamClient: "SystemAuthenticatedClient", TestFixture: "integration_tests/opensearch_crud.lua"},
	{Transport: TransportGraphQLMutation, Operation: "deletePostgres", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindPostgres, TargetScope: ScopeTeam, CurrentCheck: "authz.CanDeletePostgres", Permissions: []Permission{PermissionPostgresDelete}, EnforcementPoint: "internal/graph/postgres.resolvers.go:DeletePostgres", DownstreamClient: "SystemAuthenticatedClient", TestFixture: "integration_tests/postgres_delete.lua"},
	{Transport: TransportGraphQLMutation, Operation: "deletePostgresBackup", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindPostgresBackup, TargetScope: ScopeTeam, CurrentCheck: "authz.CanDeletePostgresBackup (strict)", Permissions: []Permission{PermissionPostgresBackupsDelete}, EnforcementPoint: "internal/persistence/postgres/backup.go:DeletePostgresBackup", DownstreamClient: "SystemAuthenticatedClient", TestFixture: "integration_tests/postgres_backups.lua", OpenPolicy: OpenPolicySensitiveAdminAccess},
	{Transport: TransportGraphQLMutation, Operation: "deleteSecret", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindSecret, TargetScope: ScopeTeam, CurrentCheck: "authz.CanDeleteSecrets", Permissions: []Permission{PermissionSecretsDelete}, EnforcementPoint: "internal/graph/secret.resolvers.go:DeleteSecret", DownstreamClient: "SystemAuthenticatedClient"},
	{Transport: TransportGraphQLMutation, Operation: "deleteServiceAccount", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindServiceAccount, TargetScope: ScopeTeam, CurrentCheck: "authz.CanDeleteServiceAccounts", Permissions: []Permission{PermissionServiceAccountsDelete}, EnforcementPoint: "internal/serviceaccount/queries.go:Delete", DownstreamClient: "DB"},
	{Transport: TransportGraphQLMutation, Operation: "deleteServiceAccountToken", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindServiceAccount, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateServiceAccounts", Permissions: []Permission{PermissionServiceAccountsTokensManage}, EnforcementPoint: "internal/serviceaccount/queries.go:DeleteToken", DownstreamClient: "DB"},
	{Transport: TransportGraphQLMutation, Operation: "deleteTunnel", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindTunnel, TargetScope: ScopeTeam, CurrentCheck: "authz.CanCreateTunnel", Permissions: []Permission{PermissionTunnelsDelete}, EnforcementPoint: "internal/tunnel/queries.go:Delete", DownstreamClient: "ImpersonatedClient", IntentionalChange: "Distinguish tunnels.delete from tunnels.create; backfill both from tunnels:create."},
	{Transport: TransportGraphQLMutation, Operation: "deleteUnleashInstance", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindUnleash, TargetScope: ScopeTeam, CurrentCheck: "authz.CanDeleteUnleash", Permissions: []Permission{PermissionUnleashDelete}, EnforcementPoint: "internal/graph/unleash.resolvers.go:DeleteUnleashInstance", DownstreamClient: "Bifrost / management K8s"},
	{Transport: TransportGraphQLMutation, Operation: "deleteValkey", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindValkey, TargetScope: ScopeTeam, CurrentCheck: "authz.CanDeleteValkey", Permissions: []Permission{PermissionValkeysDelete}, EnforcementPoint: "internal/graph/valkey.resolvers.go:DeleteValkey", DownstreamClient: "SystemAuthenticatedClient"},
	{Transport: TransportGraphQLMutation, Operation: "deleteVulnerabilitySuppressions", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindVulnerability, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateVulnerability", Permissions: []Permission{PermissionVulnerabilitiesUpdate}, EnforcementPoint: "internal/v0s/mutations.go:DeleteSuppressions", DownstreamClient: "v0s"},
	{Transport: TransportGraphQLMutation, Operation: "deleteWebhook", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindWebhook, TargetScope: ScopeTeam, CurrentCheck: "authz.CanDeleteWebhook (global requires admin)", Permissions: []Permission{PermissionWebhooksDelete}, EnforcementPoint: "internal/activitylog/webhook/queries.go:Delete", DownstreamClient: "DB"},
	{Transport: TransportGraphQLMutation, Operation: "disableReconciler", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindReconciler, TargetScope: ScopeTenant, CurrentCheck: "authz.RequireGlobalAdmin", Permissions: []Permission{PermissionReconcilersManage}, EnforcementPoint: "internal/graph/reconcilers.resolvers.go:DisableReconciler", DownstreamClient: "DB"},
	{Transport: TransportGraphQLMutation, Operation: "enableReconciler", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindReconciler, TargetScope: ScopeTenant, CurrentCheck: "authz.RequireGlobalAdmin", Permissions: []Permission{PermissionReconcilersManage}, EnforcementPoint: "internal/graph/reconcilers.resolvers.go:EnableReconciler", DownstreamClient: "DB"},
	{Transport: TransportGraphQLMutation, Operation: "removeConfigValue", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindConfig, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateConfigs", Permissions: []Permission{PermissionConfigsUpdate}, EnforcementPoint: "internal/graph/config.resolvers.go:RemoveConfigValue", DownstreamClient: "ImpersonatedClient", TestFixture: "integration_tests/configs.lua"},
	{Transport: TransportGraphQLMutation, Operation: "removeRepositoryFromTeam", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindRepository, TargetScope: ScopeTeam, CurrentCheck: "authz.CanDeleteRepositories", Permissions: []Permission{PermissionRepositoriesDelete}, EnforcementPoint: "internal/graph/repository.resolvers.go:RemoveRepositoryFromTeam", DownstreamClient: "DB"},
	{Transport: TransportGraphQLMutation, Operation: "removeSecretValue", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindSecret, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateSecrets", Permissions: []Permission{PermissionSecretsUpdate}, EnforcementPoint: "internal/graph/secret.resolvers.go:RemoveSecretValue", DownstreamClient: "SystemAuthenticatedClient"},
	{Transport: TransportGraphQLMutation, Operation: "removeTeamMember", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "authz.CanManageTeamMembers", Permissions: []Permission{PermissionTeamsMembersManage}, EnforcementPoint: "internal/graph/teams.resolvers.go:RemoveTeamMember", DownstreamClient: "DB", TestFixture: "integration_tests/manage_team_members.lua"},
	{Transport: TransportGraphQLMutation, Operation: "removeWorkloadFromServiceAccount", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindServiceAccount, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateServiceAccounts", Permissions: []Permission{PermissionServiceAccountsWorkloadBindingsManage}, EnforcementPoint: "internal/serviceaccount/binding_queries.go:RemoveWorkloadBinding", DownstreamClient: "DB"},
	{Transport: TransportGraphQLMutation, Operation: "requestTeamDeletion", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "authz.CanDeleteTeam (human only)", Permissions: []Permission{PermissionTeamsDelete}, EnforcementPoint: "internal/graph/teams.resolvers.go:RequestTeamDeletion", DownstreamClient: "DB", TestFixture: "integration_tests/confirm_team_deletion.lua"},
	{Transport: TransportGraphQLMutation, Operation: "restartApplication", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindApplication, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateApplications", Permissions: []Permission{PermissionApplicationsRestart}, EnforcementPoint: "internal/graph/applications.resolvers.go:RestartApplication", DownstreamClient: "SystemAuthenticatedClient", IntentionalChange: "Distinguish applications.restart from applications.update; backfill both from applications:update."},
	{Transport: TransportGraphQLMutation, Operation: "revokeRoleFromServiceAccount", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindServiceAccount, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateServiceAccounts + authz.CanAssignRole", Permissions: []Permission{PermissionServiceAccountsRolesManage}, EnforcementPoint: "internal/serviceaccount/queries.go:RevokeRole", DownstreamClient: "DB"},
	{Transport: TransportGraphQLMutation, Operation: "revokeTeamAccessToUnleash", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindUnleash, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateUnleash", Permissions: []Permission{PermissionUnleashUpdate}, EnforcementPoint: "internal/graph/unleash.resolvers.go:RevokeTeamAccessToUnleash", DownstreamClient: "Bifrost / management K8s"},
	{Transport: TransportGraphQLMutation, Operation: "setTeamMemberRole", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "authz.CanManageTeamMembers", Permissions: []Permission{PermissionTeamsMembersManage}, EnforcementPoint: "internal/graph/teams.resolvers.go:SetTeamMemberRole", DownstreamClient: "DB", TestFixture: "integration_tests/manage_team_members.lua"},
	{Transport: TransportGraphQLMutation, Operation: "setVulnerabilitySuppressions", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindVulnerability, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateVulnerability", Permissions: []Permission{PermissionVulnerabilitiesUpdate}, EnforcementPoint: "internal/v0s/mutations.go:SetSuppressions", DownstreamClient: "v0s"},
	{Transport: TransportGraphQLMutation, Operation: "startOpenSearchMaintenance", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindOpenSearch, TargetScope: ScopeTeam, CurrentCheck: "authz.CanStartServiceMaintenance", Permissions: []Permission{PermissionOpenSearchesMaintenanceStart}, EnforcementPoint: "internal/graph/servicemaintenance.resolvers.go:StartOpenSearchMaintenance", DownstreamClient: "Aiven API"},
	{Transport: TransportGraphQLMutation, Operation: "startValkeyMaintenance", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindValkey, TargetScope: ScopeTeam, CurrentCheck: "authz.CanStartServiceMaintenance", Permissions: []Permission{PermissionValkeysMaintenanceStart}, EnforcementPoint: "internal/graph/servicemaintenance.resolvers.go:StartValkeyMaintenance", DownstreamClient: "Aiven API"},
	{Transport: TransportGraphQLMutation, Operation: "testWebhook", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindWebhook, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateWebhook (global requires admin)", Permissions: []Permission{PermissionWebhooksUpdate}, EnforcementPoint: "internal/activitylog/webhook/queries.go:TestWebhook", DownstreamClient: "HTTP webhook dispatcher"},
	{Transport: TransportGraphQLMutation, Operation: "triggerJob", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindJob, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateJobs", Permissions: []Permission{PermissionJobsTrigger}, EnforcementPoint: "internal/graph/jobs.resolvers.go:TriggerJob", DownstreamClient: "SystemAuthenticatedClient", IntentionalChange: "Distinguish jobs.trigger from jobs.update; backfill both from jobs:update."},
	{Transport: TransportGraphQLMutation, Operation: "updateApplication", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindApplication, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateApplications", Permissions: []Permission{PermissionApplicationsUpdate}, EnforcementPoint: "internal/graph/applications.resolvers.go:UpdateApplication", DownstreamClient: "ImpersonatedClient"},
	{Transport: TransportGraphQLMutation, Operation: "updateConfig", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindConfig, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateConfigs", Permissions: []Permission{PermissionConfigsUpdate}, EnforcementPoint: "internal/graph/config.resolvers.go:UpdateConfig", DownstreamClient: "ImpersonatedClient", TestFixture: "integration_tests/configs.lua"},
	{Transport: TransportGraphQLMutation, Operation: "updateConfigValue", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindConfig, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateConfigs", Permissions: []Permission{PermissionConfigsUpdate}, EnforcementPoint: "internal/graph/config.resolvers.go:UpdateConfigValue", DownstreamClient: "ImpersonatedClient", TestFixture: "integration_tests/configs.lua"},
	{Transport: TransportGraphQLMutation, Operation: "updateImageVulnerability", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindVulnerability, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateVulnerability", Permissions: []Permission{PermissionVulnerabilitiesUpdate}, EnforcementPoint: "internal/graph/vulnerability.resolvers.go:UpdateImageVulnerability", DownstreamClient: "v13s"},
	{Transport: TransportGraphQLMutation, Operation: "updateJob", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindJob, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateJobs", Permissions: []Permission{PermissionJobsUpdate}, EnforcementPoint: "internal/graph/jobs.resolvers.go:UpdateJob", DownstreamClient: "ImpersonatedClient"},
	{Transport: TransportGraphQLMutation, Operation: "updateKafkaTopic", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindKafkaTopic, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateKafkaTopic", Permissions: []Permission{PermissionKafkaTopicsUpdate}, EnforcementPoint: "internal/graph/kafka.resolvers.go:UpdateKafkaTopic", DownstreamClient: "ImpersonatedClient"},
	{Transport: TransportGraphQLMutation, Operation: "updateOpenSearch", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindOpenSearch, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateOpenSearch", Permissions: []Permission{PermissionOpenSearchesUpdate}, EnforcementPoint: "internal/graph/opensearch.resolvers.go:UpdateOpenSearch", DownstreamClient: "SystemAuthenticatedClient", TestFixture: "integration_tests/opensearch_crud.lua"},
	{Transport: TransportGraphQLMutation, Operation: "updatePostgres", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindPostgres, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdatePostgres", Permissions: []Permission{PermissionPostgresUpdate}, EnforcementPoint: "internal/graph/postgres.resolvers.go:UpdatePostgres", DownstreamClient: "SystemAuthenticatedClient", TestFixture: "integration_tests/postgres_crud.lua"},
	{Transport: TransportGraphQLMutation, Operation: "updateSecret", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindSecret, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateSecrets", Permissions: []Permission{PermissionSecretsUpdate}, EnforcementPoint: "internal/graph/secret.resolvers.go:UpdateSecret", DownstreamClient: "SystemAuthenticatedClient"},
	{Transport: TransportGraphQLMutation, Operation: "updateSecretValue", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindSecret, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateSecrets", Permissions: []Permission{PermissionSecretsUpdate}, EnforcementPoint: "internal/graph/secret.resolvers.go:UpdateSecretValue", DownstreamClient: "SystemAuthenticatedClient"},
	{Transport: TransportGraphQLMutation, Operation: "updateServiceAccount", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindServiceAccount, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateServiceAccounts", Permissions: []Permission{PermissionServiceAccountsUpdate}, EnforcementPoint: "internal/serviceaccount/queries.go:Update", DownstreamClient: "DB"},
	{Transport: TransportGraphQLMutation, Operation: "updateServiceAccountToken", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindServiceAccount, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateServiceAccounts", Permissions: []Permission{PermissionServiceAccountsTokensManage}, EnforcementPoint: "internal/serviceaccount/queries.go:UpdateToken", DownstreamClient: "DB"},
	{Transport: TransportGraphQLMutation, Operation: "updateTeam", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateTeamMetadata", Permissions: []Permission{PermissionTeamsUpdate}, EnforcementPoint: "internal/graph/teams.resolvers.go:UpdateTeam", DownstreamClient: "DB"},
	{Transport: TransportGraphQLMutation, Operation: "updateTeamEnvironment", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindTeam, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateTeamMetadata", Permissions: []Permission{PermissionTeamsUpdate}, EnforcementPoint: "internal/graph/teams.resolvers.go:UpdateTeamEnvironment", DownstreamClient: "DB"},
	{Transport: TransportGraphQLMutation, Operation: "updateUnleashInstance", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindUnleash, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateUnleash", Permissions: []Permission{PermissionUnleashUpdate}, EnforcementPoint: "internal/graph/unleash.resolvers.go:UpdateUnleashInstance", DownstreamClient: "Bifrost / management K8s"},
	{Transport: TransportGraphQLMutation, Operation: "updateValkey", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindValkey, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateValkey", Permissions: []Permission{PermissionValkeysUpdate}, EnforcementPoint: "internal/graph/valkey.resolvers.go:UpdateValkey", DownstreamClient: "SystemAuthenticatedClient"},
	{Transport: TransportGraphQLMutation, Operation: "updateWebhook", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindWebhook, TargetScope: ScopeTeam, CurrentCheck: "authz.CanUpdateWebhook (global requires admin)", Permissions: []Permission{PermissionWebhooksUpdate}, EnforcementPoint: "internal/activitylog/webhook/queries.go:Update", DownstreamClient: "DB"},
	{Transport: TransportGraphQLMutation, Operation: "viewSecretValues", PrincipalSource: PrincipalUser, Classification: AccessAuthorized, TargetKind: TargetKindSecret, TargetScope: ScopeTeam, CurrentCheck: "authz.CanReadSecretValues (strict + reason + temporary K8s RBAC elevation)", Permissions: []Permission{PermissionSecretsReadValues}, EnforcementPoint: "internal/workload/secret/queries.go:ViewSecretValues", DownstreamClient: "ImpersonatedClient + temporary RoleBinding", OpenPolicy: OpenPolicySensitiveAdminAccess},
}

func OperationCatalog() []OperationEntry {
	out := make([]OperationEntry, 0, len(operationCatalog)+len(applyResourcePolicies))
	out = append(out, operationCatalog...)
	for _, p := range applyResourcePolicies {
		out = append(out, OperationEntry{
			Transport:         TransportRESTApply,
			Operation:         p.Resource.APIVersion + "/" + p.Resource.Kind,
			PrincipalSource:   PrincipalUser,
			Classification:    AccessAuthorized,
			TargetKind:        p.TargetKind,
			TargetScope:       ScopeTeam,
			CurrentCheck:      "authz.CanApplyKubernetesResource (strict team-wide k8s_resources:apply)",
			Permissions:       []Permission{p.CreatePermission, p.UpdatePermission},
			EnforcementPoint:  "internal/apply/apply.go:applyOne",
			DownstreamClient:  "ClusterConfigMap.TeamClient (serviceuser-<team> impersonation)",
			TestFixture:       "integration_tests/apply.lua",
			IntentionalChange: "Enforce per-resource create/update permission and two-state CEL attributes on existing + desired state.",
			OpenPolicy:        p.OpenPolicy,
		})
	}
	return out
}

// LegacyAuthorizationPermissions maps existing legacy authorization names to the
// replacement permission set used when backfilling roles and bindings.
func LegacyAuthorizationPermissions() map[string][]Permission {
	allApplyPerms := make([]Permission, 0, len(applyResourcePolicies)*2)
	seenApply := make(map[Permission]struct{}, len(applyResourcePolicies)*2)
	for _, p := range applyResourcePolicies {
		for _, perm := range []Permission{p.CreatePermission, p.UpdatePermission} {
			if _, ok := seenApply[perm]; !ok {
				seenApply[perm] = struct{}{}
				allApplyPerms = append(allApplyPerms, perm)
			}
		}
	}

	return map[string][]Permission{
		"activity_logs:read":               {},
		"teams:create":                     {PermissionTeamsCreate},
		"teams:delete":                     {PermissionTeamsDelete},
		"teams:metadata:update":            {PermissionTeamsUpdate},
		"teams:members:admin":              {PermissionTeamsMembersManage, PermissionIAMRolesCreate, PermissionIAMRolesUpdate, PermissionIAMRolesDelete, PermissionIAMBindingsRead, PermissionIAMBindingsManage},
		"service_accounts:create":          {PermissionServiceAccountsCreate},
		"service_accounts:delete":          {PermissionServiceAccountsDelete},
		"service_accounts:read":            {},
		"service_accounts:update":          {PermissionServiceAccountsUpdate, PermissionServiceAccountsTokensManage, PermissionServiceAccountsWorkloadBindingsManage, PermissionServiceAccountsRolesManage},
		"teams:secrets:create":             {PermissionSecretsCreate},
		"teams:secrets:delete":             {PermissionSecretsDelete},
		"teams:secrets:update":             {PermissionSecretsUpdate},
		"teams:secrets:read":               {},
		"teams:secrets:list":               {},
		"teams:secrets:read-values":        {PermissionSecretsReadValues},
		"teams:elevations:create":          {},
		"teams:configs:create":             {PermissionConfigsCreate},
		"teams:configs:update":             {PermissionConfigsUpdate},
		"teams:configs:delete":             {PermissionConfigsDelete},
		"repositories:create":              {PermissionRepositoriesCreate},
		"repositories:delete":              {PermissionRepositoriesDelete},
		"applications:update":              {PermissionApplicationsUpdate, PermissionApplicationsRestart},
		"applications:delete":              {PermissionApplicationsDelete},
		"jobs:update":                      {PermissionJobsUpdate, PermissionJobsTrigger},
		"jobs:delete":                      {PermissionJobsDelete},
		"deploy_key:read":                  {PermissionDeployKeysRead},
		"deploy_key:update":                {PermissionDeployKeysUpdate},
		"unleash:create":                   {PermissionUnleashCreate},
		"unleash:update":                   {PermissionUnleashUpdate},
		"unleash:delete":                   {PermissionUnleashDelete},
		"service_maintenance:update:start": {PermissionValkeysMaintenanceStart, PermissionOpenSearchesMaintenanceStart},
		"vulnerability:update":             {PermissionVulnerabilitiesUpdate},
		"valkeys:create":                   {PermissionValkeysCreate},
		"valkeys:update":                   {PermissionValkeysUpdate},
		"valkeys:delete":                   {PermissionValkeysDelete},
		"valkey:credentials:create":        {PermissionValkeysCredentialsCreate},
		"opensearches:create":              {PermissionOpenSearchesCreate},
		"opensearches:update":              {PermissionOpenSearchesUpdate},
		"opensearches:delete":              {PermissionOpenSearchesDelete},
		"opensearch:credentials:create":    {PermissionOpenSearchesCredentialsCreate},
		"kafka:update":                     {PermissionKafkaTopicsUpdate},
		"kafka:credentials:create":         {PermissionKafkaTopicsCredentialsCreate},
		"postgres:create":                  {PermissionPostgresCreate},
		"postgres:update":                  {PermissionPostgresUpdate},
		"postgres:delete":                  {PermissionPostgresDelete},
		"postgres:access:grant":            {PermissionPostgresAccessGrant},
		"postgres:backups:read":            {PermissionPostgresBackupsRead},
		"postgres:backups:create":          {PermissionPostgresBackupsCreate},
		"postgres:backups:delete":          {PermissionPostgresBackupsDelete},
		"tunnels:create":                   {PermissionTunnelsCreate, PermissionTunnelsDelete},
		"webhooks:read":                    {PermissionWebhooksRead},
		"webhooks:create":                  {PermissionWebhooksCreate},
		"webhooks:update":                  {PermissionWebhooksUpdate},
		"webhooks:delete":                  {PermissionWebhooksDelete},
		"k8s_resources:apply":              allApplyPerms,
	}
}
