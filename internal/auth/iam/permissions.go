package iam

import (
	"slices"
)

type ScopeType string

const (
	ScopeTenant   ScopeType = "TENANT"
	ScopeTeam     ScopeType = "TEAM"
	ScopeResource ScopeType = "RESOURCE"
)

type PrincipalKind string

const (
	PrincipalUser             PrincipalKind = "USER"
	PrincipalServiceAccount   PrincipalKind = "SERVICE_ACCOUNT"
	PrincipalGitHubRepository PrincipalKind = "GITHUB_REPOSITORY"
	PrincipalSystem           PrincipalKind = "SYSTEM"
)

type TargetKind string

const (
	TargetKindTenant                TargetKind = "Tenant"
	TargetKindTeam                  TargetKind = "Team"
	TargetKindRole                  TargetKind = "Role"
	TargetKindRoleBinding           TargetKind = "RoleBinding"
	TargetKindApplication           TargetKind = "Application"
	TargetKindJob                   TargetKind = "Job"
	TargetKindWorkloadImage         TargetKind = "WorkloadImage"
	TargetKindSecret                TargetKind = "Secret"
	TargetKindConfig                TargetKind = "Config"
	TargetKindPostgres              TargetKind = "Postgres"
	TargetKindPostgresAccess        TargetKind = "PostgresAccess"
	TargetKindPostgresBackup        TargetKind = "PostgresBackup"
	TargetKindValkey                TargetKind = "Valkey"
	TargetKindOpenSearch            TargetKind = "OpenSearch"
	TargetKindKafkaTopic            TargetKind = "KafkaTopic"
	TargetKindUnleash               TargetKind = "Unleash"
	TargetKindUnleashToken          TargetKind = "UnleashToken"
	TargetKindTunnel                TargetKind = "Tunnel"
	TargetKindVulnerability         TargetKind = "Vulnerability"
	TargetKindRepository            TargetKind = "Repository"
	TargetKindDeployKey             TargetKind = "DeployKey"
	TargetKindServiceAccount        TargetKind = "ServiceAccount"
	TargetKindWebhook               TargetKind = "Webhook"
	TargetKindReconciler            TargetKind = "Reconciler"
	TargetKindUserSync              TargetKind = "UserSync"
	TargetKindAivenResource         TargetKind = "AivenResource"
	TargetKindAuthClient            TargetKind = "AuthClient"
	TargetKindAutoscaler            TargetKind = "Autoscaler"
	TargetKindBigQueryTable         TargetKind = "BigQueryTable"
	TargetKindPubSubTopic           TargetKind = "PubSubTopic"
	TargetKindLogSink               TargetKind = "LogSink"
	TargetKindCloudIAMPolicy        TargetKind = "CloudIAMPolicy"
	TargetKindAPIGateway            TargetKind = "APIGateway"
	TargetKindMonitoringRule        TargetKind = "MonitoringRule"
	TargetKindNetworkResource       TargetKind = "NetworkResource"
	TargetKindStorageClaim          TargetKind = "StorageClaim"
	TargetKindClusterServiceAccount TargetKind = "ClusterServiceAccount"
	TargetKindClusterRBAC           TargetKind = "ClusterRBAC"
)

type OpenPolicyDecision string

const (
	OpenPolicyNone                     OpenPolicyDecision = ""
	OpenPolicySensitiveAdminAccess     OpenPolicyDecision = "SENSITIVE_ADMIN_ACCESS"
	OpenPolicyRepoLockDeleteUnowned    OpenPolicyDecision = "REPO_LOCK_FIRST_DELETE_ON_UNOWNED"
	OpenPolicyClusterScopedApplyTarget OpenPolicyDecision = "CLUSTER_SCOPED_APPLY_DOWNSTREAM_RBAC"
)

type Permission string

const (
	PermissionTeamsCreate        Permission = "teams.create"
	PermissionTeamsUpdate        Permission = "teams.update"
	PermissionTeamsDelete        Permission = "teams.delete"
	PermissionTeamsMembersManage Permission = "teams.members.manage"

	PermissionIAMRolesCreate    Permission = "iam.roles.create"
	PermissionIAMRolesUpdate    Permission = "iam.roles.update"
	PermissionIAMRolesDelete    Permission = "iam.roles.delete"
	PermissionIAMBindingsRead   Permission = "iam.bindings.read"
	PermissionIAMBindingsManage Permission = "iam.bindings.manage"

	PermissionApplicationsCreate  Permission = "applications.create"
	PermissionApplicationsUpdate  Permission = "applications.update"
	PermissionApplicationsDelete  Permission = "applications.delete"
	PermissionApplicationsRestart Permission = "applications.restart"

	PermissionJobsCreate  Permission = "jobs.create"
	PermissionJobsUpdate  Permission = "jobs.update"
	PermissionJobsDelete  Permission = "jobs.delete"
	PermissionJobsTrigger Permission = "jobs.trigger"

	PermissionWorkloadImagesCreate Permission = "workload_images.create"
	PermissionWorkloadImagesUpdate Permission = "workload_images.update"

	PermissionSecretsCreate     Permission = "secrets.create"
	PermissionSecretsUpdate     Permission = "secrets.update"
	PermissionSecretsDelete     Permission = "secrets.delete"
	PermissionSecretsReadValues Permission = "secrets.read_values"

	PermissionConfigsCreate Permission = "configs.create"
	PermissionConfigsUpdate Permission = "configs.update"
	PermissionConfigsDelete Permission = "configs.delete"

	PermissionPostgresCreate        Permission = "postgres.create"
	PermissionPostgresUpdate        Permission = "postgres.update"
	PermissionPostgresDelete        Permission = "postgres.delete"
	PermissionPostgresAccessGrant   Permission = "postgres.access.grant"
	PermissionPostgresBackupsRead   Permission = "postgres.backups.read"
	PermissionPostgresBackupsCreate Permission = "postgres.backups.create"
	PermissionPostgresBackupsDelete Permission = "postgres.backups.delete"

	PermissionValkeysCreate            Permission = "valkeys.create"
	PermissionValkeysUpdate            Permission = "valkeys.update"
	PermissionValkeysDelete            Permission = "valkeys.delete"
	PermissionValkeysCredentialsCreate Permission = "valkeys.credentials.create"
	PermissionValkeysMaintenanceStart  Permission = "valkeys.maintenance.start"

	PermissionOpenSearchesCreate            Permission = "opensearches.create"
	PermissionOpenSearchesUpdate            Permission = "opensearches.update"
	PermissionOpenSearchesDelete            Permission = "opensearches.delete"
	PermissionOpenSearchesCredentialsCreate Permission = "opensearches.credentials.create"
	PermissionOpenSearchesMaintenanceStart  Permission = "opensearches.maintenance.start"

	PermissionKafkaTopicsCreate            Permission = "kafka_topics.create"
	PermissionKafkaTopicsUpdate            Permission = "kafka_topics.update"
	PermissionKafkaTopicsCredentialsCreate Permission = "kafka_topics.credentials.create"

	PermissionUnleashCreate       Permission = "unleash.create"
	PermissionUnleashUpdate       Permission = "unleash.update"
	PermissionUnleashDelete       Permission = "unleash.delete"
	PermissionUnleashTokensCreate Permission = "unleash_tokens.create"
	PermissionUnleashTokensUpdate Permission = "unleash_tokens.update"

	PermissionTunnelsCreate Permission = "tunnels.create"
	PermissionTunnelsDelete Permission = "tunnels.delete"

	PermissionVulnerabilitiesUpdate Permission = "vulnerabilities.update"

	PermissionRepositoriesCreate Permission = "repositories.create"
	PermissionRepositoriesDelete Permission = "repositories.delete"

	PermissionDeployKeysRead   Permission = "deploy_keys.read"
	PermissionDeployKeysUpdate Permission = "deploy_keys.update"

	PermissionServiceAccountsCreate                 Permission = "service_accounts.create"
	PermissionServiceAccountsUpdate                 Permission = "service_accounts.update"
	PermissionServiceAccountsDelete                 Permission = "service_accounts.delete"
	PermissionServiceAccountsTokensManage           Permission = "service_accounts.tokens.manage"
	PermissionServiceAccountsWorkloadBindingsManage Permission = "service_accounts.workload_bindings.manage"
	PermissionServiceAccountsRolesManage            Permission = "service_accounts.roles.manage"

	PermissionWebhooksRead   Permission = "webhooks.read"
	PermissionWebhooksCreate Permission = "webhooks.create"
	PermissionWebhooksUpdate Permission = "webhooks.update"
	PermissionWebhooksDelete Permission = "webhooks.delete"

	PermissionReconcilersReadAdmin Permission = "reconcilers.read_admin"
	PermissionReconcilersManage    Permission = "reconcilers.manage"
	PermissionUserSyncRead         Permission = "usersync.read"

	PermissionAivenResourcesCreate         Permission = "aiven_resources.create"
	PermissionAivenResourcesUpdate         Permission = "aiven_resources.update"
	PermissionAuthClientsCreate            Permission = "auth_clients.create"
	PermissionAuthClientsUpdate            Permission = "auth_clients.update"
	PermissionAutoscalersCreate            Permission = "autoscalers.create"
	PermissionAutoscalersUpdate            Permission = "autoscalers.update"
	PermissionBigQueryTablesCreate         Permission = "bigquery_tables.create"
	PermissionBigQueryTablesUpdate         Permission = "bigquery_tables.update"
	PermissionPubSubTopicsCreate           Permission = "pubsub_topics.create"
	PermissionPubSubTopicsUpdate           Permission = "pubsub_topics.update"
	PermissionLogSinksCreate               Permission = "log_sinks.create"
	PermissionLogSinksUpdate               Permission = "log_sinks.update"
	PermissionCloudIAMPoliciesCreate       Permission = "cloud_iam_policies.create"
	PermissionCloudIAMPoliciesUpdate       Permission = "cloud_iam_policies.update"
	PermissionAPIGatewaysCreate            Permission = "api_gateways.create"
	PermissionAPIGatewaysUpdate            Permission = "api_gateways.update"
	PermissionMonitoringRulesCreate        Permission = "monitoring_rules.create"
	PermissionMonitoringRulesUpdate        Permission = "monitoring_rules.update"
	PermissionNetworkResourcesCreate       Permission = "network_resources.create"
	PermissionNetworkResourcesUpdate       Permission = "network_resources.update"
	PermissionStorageClaimsCreate          Permission = "storage_claims.create"
	PermissionStorageClaimsUpdate          Permission = "storage_claims.update"
	PermissionClusterServiceAccountsCreate Permission = "cluster_service_accounts.create"
	PermissionClusterServiceAccountsUpdate Permission = "cluster_service_accounts.update"
	PermissionClusterRBACCreate            Permission = "cluster_rbac.create"
	PermissionClusterRBACUpdate            Permission = "cluster_rbac.update"
)

type PermissionSpec struct {
	Permission         Permission
	Description        string
	TargetKind         TargetKind
	AllowedScopes      []ScopeType
	AllowedPrincipals  []PrincipalKind
	SupportsEnvAttr    bool
	SupportsLabelsAttr bool
	TwoStateUpdate     bool
	IndirectPower      string
	OpenPolicy         OpenPolicyDecision
}

func (p PermissionSpec) SupportsScope(s ScopeType) bool {
	return slices.Contains(p.AllowedScopes, s)
}

func (p PermissionSpec) AllowsPrincipal(kind PrincipalKind) bool {
	return slices.Contains(p.AllowedPrincipals, kind)
}

var (
	allCallerPrincipals  = []PrincipalKind{PrincipalUser, PrincipalServiceAccount, PrincipalGitHubRepository}
	humanAndSAPrincipals = []PrincipalKind{PrincipalUser, PrincipalServiceAccount}
	humanOnlyPrincipals  = []PrincipalKind{PrincipalUser}
	tenantAndTeamScopes  = []ScopeType{ScopeTenant, ScopeTeam}
	tenantOnlyScope      = []ScopeType{ScopeTenant}
	teamOnlyScope        = []ScopeType{ScopeTeam}
)

var permissionSpecs = []PermissionSpec{
	{
		Permission:        PermissionTeamsCreate,
		Description:       "Create a new team in the tenant.",
		TargetKind:        TargetKindTeam,
		AllowedScopes:     tenantOnlyScope,
		AllowedPrincipals: humanAndSAPrincipals,
	},
	{
		Permission:        PermissionTeamsUpdate,
		Description:       "Update team metadata and team environment settings.",
		TargetKind:        TargetKindTeam,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: allCallerPrincipals,
		SupportsEnvAttr:   true,
	},
	{
		Permission:        PermissionTeamsDelete,
		Description:       "Request and confirm permanent deletion of a team.",
		TargetKind:        TargetKindTeam,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: humanOnlyPrincipals,
	},
	{
		Permission:        PermissionTeamsMembersManage,
		Description:       "Manage team roster membership.",
		TargetKind:        TargetKindTeam,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: humanAndSAPrincipals,
		IndirectPower:     "Modifies reconciled external Google, Entra ID, and GitHub group membership.",
	},
	{
		Permission:        PermissionIAMRolesCreate,
		Description:       "Create custom roles at tenant or team scope.",
		TargetKind:        TargetKindRole,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: humanAndSAPrincipals,
		IndirectPower:     "Defines reusable permission sets selectable within scope.",
	},
	{
		Permission:        PermissionIAMRolesUpdate,
		Description:       "Update custom role metadata and permissions.",
		TargetKind:        TargetKindRole,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: humanAndSAPrincipals,
		IndirectPower:     "Modifies custom role contents; cannot expand existing bindings beyond recorded delegation limits.",
	},
	{
		Permission:        PermissionIAMRolesDelete,
		Description:       "Delete custom roles.",
		TargetKind:        TargetKindRole,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: humanAndSAPrincipals,
	},
	{
		Permission:        PermissionIAMBindingsRead,
		Description:       "Inspect active and historical role bindings, issuers, and delegation limits.",
		TargetKind:        TargetKindRoleBinding,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: humanAndSAPrincipals,
	},
	{
		Permission:        PermissionIAMBindingsManage,
		Description:       "Grant, renew, and revoke role bindings within delegatable limits.",
		TargetKind:        TargetKindRoleBinding,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: humanAndSAPrincipals,
		IndirectPower:     "Delegates permissions within caller's delegatable ceiling.",
	},

	// Applications
	{
		Permission:         PermissionApplicationsCreate,
		Description:        "Create applications.",
		TargetKind:         TargetKindApplication,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionApplicationsUpdate,
		Description:        "Update application configuration, replicas, environment variables, and image.",
		TargetKind:         TargetKindApplication,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
	},
	{
		Permission:         PermissionApplicationsDelete,
		Description:        "Delete applications.",
		TargetKind:         TargetKindApplication,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionApplicationsRestart,
		Description:        "Restart running application instances.",
		TargetKind:         TargetKindApplication,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},

	// Jobs
	{
		Permission:         PermissionJobsCreate,
		Description:        "Create jobs and batch runs.",
		TargetKind:         TargetKindJob,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionJobsUpdate,
		Description:        "Update job configuration, schedule, environment variables, and image.",
		TargetKind:         TargetKindJob,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
	},
	{
		Permission:         PermissionJobsDelete,
		Description:        "Delete jobs and job runs.",
		TargetKind:         TargetKindJob,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionJobsTrigger,
		Description:        "Trigger an immediate run of a job.",
		TargetKind:         TargetKindJob,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},

	// Standalone workload image resources
	{
		Permission:         PermissionWorkloadImagesCreate,
		Description:        "Create workload image resources.",
		TargetKind:         TargetKindWorkloadImage,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionWorkloadImagesUpdate,
		Description:        "Update workload image resources.",
		TargetKind:         TargetKindWorkloadImage,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
	},

	// Secrets
	{
		Permission:         PermissionSecretsCreate,
		Description:        "Create secrets.",
		TargetKind:         TargetKindSecret,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionSecretsUpdate,
		Description:        "Update secret values and labels.",
		TargetKind:         TargetKindSecret,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
	},
	{
		Permission:         PermissionSecretsDelete,
		Description:        "Delete secrets.",
		TargetKind:         TargetKindSecret,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionSecretsReadValues,
		Description:        "Read secret cleartext values with temporary elevation and audit reason.",
		TargetKind:         TargetKindSecret,
		AllowedScopes:      teamOnlyScope,
		AllowedPrincipals:  humanOnlyPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		OpenPolicy:         OpenPolicySensitiveAdminAccess,
	},

	// Configs
	{
		Permission:         PermissionConfigsCreate,
		Description:        "Create configuration resources.",
		TargetKind:         TargetKindConfig,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionConfigsUpdate,
		Description:        "Update configuration values and labels.",
		TargetKind:         TargetKindConfig,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
	},
	{
		Permission:         PermissionConfigsDelete,
		Description:        "Delete configuration resources.",
		TargetKind:         TargetKindConfig,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},

	// Postgres
	{
		Permission:         PermissionPostgresCreate,
		Description:        "Create Postgres instances.",
		TargetKind:         TargetKindPostgres,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionPostgresUpdate,
		Description:        "Update Postgres instances.",
		TargetKind:         TargetKindPostgres,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
	},
	{
		Permission:         PermissionPostgresDelete,
		Description:        "Delete Postgres instances.",
		TargetKind:         TargetKindPostgres,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:        PermissionPostgresAccessGrant,
		Description:       "Request temporary personal credentials for a Postgres instance.",
		TargetKind:        TargetKindPostgresAccess,
		AllowedScopes:     teamOnlyScope,
		AllowedPrincipals: humanOnlyPrincipals,
		SupportsEnvAttr:   true,
		IndirectPower:     "Issues temporary database relay credentials for the caller.",
		OpenPolicy:        OpenPolicySensitiveAdminAccess,
	},
	{
		Permission:        PermissionPostgresBackupsRead,
		Description:       "Read standalone Postgres backups and restore from them.",
		TargetKind:        TargetKindPostgresBackup,
		AllowedScopes:     teamOnlyScope,
		AllowedPrincipals: allCallerPrincipals,
		SupportsEnvAttr:   true,
		OpenPolicy:        OpenPolicySensitiveAdminAccess,
	},
	{
		Permission:        PermissionPostgresBackupsCreate,
		Description:       "Request standalone Postgres backups.",
		TargetKind:        TargetKindPostgresBackup,
		AllowedScopes:     teamOnlyScope,
		AllowedPrincipals: allCallerPrincipals,
		SupportsEnvAttr:   true,
		OpenPolicy:        OpenPolicySensitiveAdminAccess,
	},
	{
		Permission:        PermissionPostgresBackupsDelete,
		Description:       "Delete standalone Postgres backups.",
		TargetKind:        TargetKindPostgresBackup,
		AllowedScopes:     teamOnlyScope,
		AllowedPrincipals: allCallerPrincipals,
		SupportsEnvAttr:   true,
		OpenPolicy:        OpenPolicySensitiveAdminAccess,
	},

	// Valkey
	{
		Permission:         PermissionValkeysCreate,
		Description:        "Create Valkey instances.",
		TargetKind:         TargetKindValkey,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionValkeysUpdate,
		Description:        "Update Valkey instances.",
		TargetKind:         TargetKindValkey,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
	},
	{
		Permission:         PermissionValkeysDelete,
		Description:        "Delete Valkey instances.",
		TargetKind:         TargetKindValkey,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionValkeysCredentialsCreate,
		Description:        "Issue temporary credentials for a Valkey instance.",
		TargetKind:         TargetKindValkey,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		IndirectPower:      "Issues temporary Valkey connection credentials.",
	},
	{
		Permission:         PermissionValkeysMaintenanceStart,
		Description:        "Start pending maintenance updates on a Valkey instance.",
		TargetKind:         TargetKindValkey,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},

	// OpenSearch
	{
		Permission:         PermissionOpenSearchesCreate,
		Description:        "Create OpenSearch instances.",
		TargetKind:         TargetKindOpenSearch,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionOpenSearchesUpdate,
		Description:        "Update OpenSearch instances.",
		TargetKind:         TargetKindOpenSearch,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
	},
	{
		Permission:         PermissionOpenSearchesDelete,
		Description:        "Delete OpenSearch instances.",
		TargetKind:         TargetKindOpenSearch,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionOpenSearchesCredentialsCreate,
		Description:        "Issue temporary credentials for an OpenSearch instance.",
		TargetKind:         TargetKindOpenSearch,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		IndirectPower:      "Issues temporary OpenSearch connection credentials.",
	},
	{
		Permission:         PermissionOpenSearchesMaintenanceStart,
		Description:        "Start pending maintenance updates on an OpenSearch instance.",
		TargetKind:         TargetKindOpenSearch,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},

	// Kafka
	{
		Permission:         PermissionKafkaTopicsCreate,
		Description:        "Create Kafka topics.",
		TargetKind:         TargetKindKafkaTopic,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionKafkaTopicsUpdate,
		Description:        "Update Kafka topics.",
		TargetKind:         TargetKindKafkaTopic,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
	},
	{
		Permission:         PermissionKafkaTopicsCredentialsCreate,
		Description:        "Issue temporary Kafka credentials.",
		TargetKind:         TargetKindKafkaTopic,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		IndirectPower:      "Issues temporary Kafka TLS client credentials.",
	},

	// Unleash
	{
		Permission:        PermissionUnleashCreate,
		Description:       "Create Unleash instances for a team.",
		TargetKind:        TargetKindUnleash,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: allCallerPrincipals,
	},
	{
		Permission:        PermissionUnleashUpdate,
		Description:       "Update Unleash instances and allowed team access.",
		TargetKind:        TargetKindUnleash,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: allCallerPrincipals,
	},
	{
		Permission:        PermissionUnleashDelete,
		Description:       "Delete Unleash instances.",
		TargetKind:        TargetKindUnleash,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: allCallerPrincipals,
	},
	{
		Permission:         PermissionUnleashTokensCreate,
		Description:        "Create Unleash API token resources.",
		TargetKind:         TargetKindUnleashToken,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		IndirectPower:      "Provisions Unleash API tokens into cluster secrets.",
	},
	{
		Permission:         PermissionUnleashTokensUpdate,
		Description:        "Update Unleash API token resources.",
		TargetKind:         TargetKindUnleashToken,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
		IndirectPower:      "Modifies Unleash API token provisioning.",
	},

	// Tunnels
	{
		Permission:        PermissionTunnelsCreate,
		Description:       "Create WireGuard tunnels.",
		TargetKind:        TargetKindTunnel,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: allCallerPrincipals,
		SupportsEnvAttr:   true,
		IndirectPower:     "Opens authenticated tunnel connectivity to target endpoints.",
	},
	{
		Permission:        PermissionTunnelsDelete,
		Description:       "Delete WireGuard tunnels.",
		TargetKind:        TargetKindTunnel,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: allCallerPrincipals,
		SupportsEnvAttr:   true,
	},

	// Vulnerabilities
	{
		Permission:         PermissionVulnerabilitiesUpdate,
		Description:        "Create, update, and remove vulnerability suppressions and assessments.",
		TargetKind:         TargetKindVulnerability,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},

	// GitHub repositories
	{
		Permission:        PermissionRepositoriesCreate,
		Description:       "Link a GitHub repository to a team.",
		TargetKind:        TargetKindRepository,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: allCallerPrincipals,
		IndirectPower:     "Authorizes GitHub Actions OIDC runs from the linked repository to act on the team.",
	},
	{
		Permission:        PermissionRepositoriesDelete,
		Description:       "Unlink a GitHub repository from a team.",
		TargetKind:        TargetKindRepository,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: allCallerPrincipals,
	},

	// Deploy keys
	{
		Permission:        PermissionDeployKeysRead,
		Description:       "Read a team's deployment key.",
		TargetKind:        TargetKindDeployKey,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: allCallerPrincipals,
		IndirectPower:     "Reveals team deployment key usable to authenticate deployments via hookd.",
	},
	{
		Permission:        PermissionDeployKeysUpdate,
		Description:       "Rotate a team's deployment key.",
		TargetKind:        TargetKindDeployKey,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: allCallerPrincipals,
		IndirectPower:     "Rotates and returns team deployment key.",
	},

	// Service accounts
	{
		Permission:        PermissionServiceAccountsCreate,
		Description:       "Create tenant or team service accounts.",
		TargetKind:        TargetKindServiceAccount,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: humanAndSAPrincipals,
		IndirectPower:     "Creates machine principals.",
	},
	{
		Permission:        PermissionServiceAccountsUpdate,
		Description:       "Update service account metadata.",
		TargetKind:        TargetKindServiceAccount,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: humanAndSAPrincipals,
	},
	{
		Permission:        PermissionServiceAccountsDelete,
		Description:       "Delete service accounts.",
		TargetKind:        TargetKindServiceAccount,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: humanAndSAPrincipals,
	},
	{
		Permission:        PermissionServiceAccountsTokensManage,
		Description:       "Create, update, and delete static API tokens for service accounts.",
		TargetKind:        TargetKindServiceAccount,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: humanAndSAPrincipals,
		IndirectPower:     "Issues bearer tokens acting with all permissions of the target service account.",
	},
	{
		Permission:        PermissionServiceAccountsWorkloadBindingsManage,
		Description:       "Bind and unbind workloads to authenticate as a service account via projected OIDC tokens.",
		TargetKind:        TargetKindServiceAccount,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: humanAndSAPrincipals,
		SupportsEnvAttr:   true,
		IndirectPower:     "Allows a cluster workload to authenticate as the bound service account.",
	},
	{
		Permission:        PermissionServiceAccountsRolesManage,
		Description:       "Assign and revoke roles on a service account within delegatable limits.",
		TargetKind:        TargetKindServiceAccount,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: humanAndSAPrincipals,
		IndirectPower:     "Grants permissions to a service account subject to caller delegation authority.",
	},

	// Webhooks
	{
		Permission:        PermissionWebhooksRead,
		Description:       "Read webhook subscriptions and delivery logs.",
		TargetKind:        TargetKindWebhook,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: allCallerPrincipals,
	},
	{
		Permission:        PermissionWebhooksCreate,
		Description:       "Create webhook subscriptions.",
		TargetKind:        TargetKindWebhook,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: allCallerPrincipals,
	},
	{
		Permission:        PermissionWebhooksUpdate,
		Description:       "Update and test webhook subscriptions.",
		TargetKind:        TargetKindWebhook,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: allCallerPrincipals,
	},
	{
		Permission:        PermissionWebhooksDelete,
		Description:       "Delete webhook subscriptions.",
		TargetKind:        TargetKindWebhook,
		AllowedScopes:     tenantAndTeamScopes,
		AllowedPrincipals: allCallerPrincipals,
	},

	// Platform administration
	{
		Permission:        PermissionReconcilersReadAdmin,
		Description:       "Read reconciler configuration status and errors.",
		TargetKind:        TargetKindReconciler,
		AllowedScopes:     tenantOnlyScope,
		AllowedPrincipals: humanAndSAPrincipals,
	},
	{
		Permission:        PermissionReconcilersManage,
		Description:       "Configure, enable, and disable platform reconcilers.",
		TargetKind:        TargetKindReconciler,
		AllowedScopes:     tenantOnlyScope,
		AllowedPrincipals: humanAndSAPrincipals,
		IndirectPower:     "Controls external directory, cloud, and repository synchronization.",
	},
	{
		Permission:        PermissionUserSyncRead,
		Description:       "Read directory user synchronization audit logs.",
		TargetKind:        TargetKindUserSync,
		AllowedScopes:     tenantOnlyScope,
		AllowedPrincipals: humanAndSAPrincipals,
	},

	// Additional REST apply resource families
	{
		Permission:         PermissionAivenResourcesCreate,
		Description:        "Create Aiven application and service integration resources.",
		TargetKind:         TargetKindAivenResource,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		IndirectPower:      "Provisions Aiven credentials and integrations in cluster.",
	},
	{
		Permission:         PermissionAivenResourcesUpdate,
		Description:        "Update Aiven application and service integration resources.",
		TargetKind:         TargetKindAivenResource,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
		IndirectPower:      "Modifies Aiven credentials and integrations in cluster.",
	},
	{
		Permission:         PermissionAuthClientsCreate,
		Description:        "Create identity provider client resources (Entra ID).",
		TargetKind:         TargetKindAuthClient,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		IndirectPower:      "Provisions OAuth2/OIDC client credentials in cluster.",
	},
	{
		Permission:         PermissionAuthClientsUpdate,
		Description:        "Update identity provider client resources (Entra ID).",
		TargetKind:         TargetKindAuthClient,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
		IndirectPower:      "Modifies OAuth2/OIDC client credentials in cluster.",
	},
	{
		Permission:         PermissionAutoscalersCreate,
		Description:        "Create horizontal pod autoscalers.",
		TargetKind:         TargetKindAutoscaler,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionAutoscalersUpdate,
		Description:        "Update horizontal pod autoscalers.",
		TargetKind:         TargetKindAutoscaler,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
	},
	{
		Permission:         PermissionBigQueryTablesCreate,
		Description:        "Create BigQuery table resources.",
		TargetKind:         TargetKindBigQueryTable,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionBigQueryTablesUpdate,
		Description:        "Update BigQuery table resources.",
		TargetKind:         TargetKindBigQueryTable,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
	},
	{
		Permission:         PermissionPubSubTopicsCreate,
		Description:        "Create Pub/Sub topic resources.",
		TargetKind:         TargetKindPubSubTopic,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionPubSubTopicsUpdate,
		Description:        "Update Pub/Sub topic resources.",
		TargetKind:         TargetKindPubSubTopic,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
	},
	{
		Permission:         PermissionLogSinksCreate,
		Description:        "Create Cloud Logging sink resources.",
		TargetKind:         TargetKindLogSink,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionLogSinksUpdate,
		Description:        "Update Cloud Logging sink resources.",
		TargetKind:         TargetKindLogSink,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
	},
	{
		Permission:         PermissionCloudIAMPoliciesCreate,
		Description:        "Create cloud IAM policy member bindings via Config Connector.",
		TargetKind:         TargetKindCloudIAMPolicy,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		IndirectPower:      "Grants cloud IAM permissions within the team's cloud project.",
	},
	{
		Permission:         PermissionCloudIAMPoliciesUpdate,
		Description:        "Update cloud IAM policy member bindings via Config Connector.",
		TargetKind:         TargetKindCloudIAMPolicy,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
		IndirectPower:      "Modifies cloud IAM permissions within the team's cloud project.",
	},
	{
		Permission:         PermissionAPIGatewaysCreate,
		Description:        "Create KrakenD API gateway and endpoint resources.",
		TargetKind:         TargetKindAPIGateway,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionAPIGatewaysUpdate,
		Description:        "Update KrakenD API gateway and endpoint resources.",
		TargetKind:         TargetKindAPIGateway,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
	},
	{
		Permission:         PermissionMonitoringRulesCreate,
		Description:        "Create Prometheus probes, rules, monitors, and alert configurations.",
		TargetKind:         TargetKindMonitoringRule,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionMonitoringRulesUpdate,
		Description:        "Update Prometheus probes, rules, monitors, and alert configurations.",
		TargetKind:         TargetKindMonitoringRule,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
	},
	{
		Permission:         PermissionNetworkResourcesCreate,
		Description:        "Create Ingress, NetworkPolicy, Service, and Endpoints resources.",
		TargetKind:         TargetKindNetworkResource,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionNetworkResourcesUpdate,
		Description:        "Update Ingress, NetworkPolicy, Service, and Endpoints resources.",
		TargetKind:         TargetKindNetworkResource,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
	},
	{
		Permission:         PermissionStorageClaimsCreate,
		Description:        "Create PersistentVolumeClaim resources.",
		TargetKind:         TargetKindStorageClaim,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
	},
	{
		Permission:         PermissionStorageClaimsUpdate,
		Description:        "Update PersistentVolumeClaim resources.",
		TargetKind:         TargetKindStorageClaim,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
	},
	{
		Permission:         PermissionClusterServiceAccountsCreate,
		Description:        "Create cluster ServiceAccount resources.",
		TargetKind:         TargetKindClusterServiceAccount,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		IndirectPower:      "Creates cluster ServiceAccounts usable by workloads.",
	},
	{
		Permission:         PermissionClusterServiceAccountsUpdate,
		Description:        "Update cluster ServiceAccount resources.",
		TargetKind:         TargetKindClusterServiceAccount,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
		IndirectPower:      "Modifies cluster ServiceAccounts usable by workloads.",
	},
	{
		Permission:         PermissionClusterRBACCreate,
		Description:        "Create Role, RoleBinding, ClusterRole, and ClusterRoleBinding resources.",
		TargetKind:         TargetKindClusterRBAC,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		IndirectPower:      "Grants cluster RBAC permissions subject to team serviceuser ceiling.",
		OpenPolicy:         OpenPolicyClusterScopedApplyTarget,
	},
	{
		Permission:         PermissionClusterRBACUpdate,
		Description:        "Update Role, RoleBinding, ClusterRole, and ClusterRoleBinding resources.",
		TargetKind:         TargetKindClusterRBAC,
		AllowedScopes:      tenantAndTeamScopes,
		AllowedPrincipals:  allCallerPrincipals,
		SupportsEnvAttr:    true,
		SupportsLabelsAttr: true,
		TwoStateUpdate:     true,
		IndirectPower:      "Modifies cluster RBAC permissions subject to team serviceuser ceiling.",
		OpenPolicy:         OpenPolicyClusterScopedApplyTarget,
	},
}

var permissionIndex = func() map[Permission]PermissionSpec {
	idx := make(map[Permission]PermissionSpec, len(permissionSpecs))
	for _, spec := range permissionSpecs {
		idx[spec.Permission] = spec
	}
	return idx
}()

func AllPermissions() []PermissionSpec {
	return slices.Clone(permissionSpecs)
}

func LookupPermission(p Permission) (PermissionSpec, bool) {
	spec, ok := permissionIndex[p]
	return spec, ok
}
