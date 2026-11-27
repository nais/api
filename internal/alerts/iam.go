package alerts

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindMonitoringRule iam.TargetKind = "MonitoringRule"

	PermissionCreate iam.Permission = "monitoring_rules.create"
	PermissionUpdate iam.Permission = "monitoring_rules.update"
)

func init() {
	iam.RegisterPermissions(
		TargetKindMonitoringRule,
		iam.Action(PermissionCreate, "Create Prometheus probes, rules, monitors, and alert configurations.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository)),
		iam.Action(PermissionUpdate, "Update Prometheus probes, rules, monitors, and alert configurations.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.TwoState(),
			iam.GrantTo(iam.RoleIDTeamMember, iam.RoleIDGitHubRepository)),
	)

	iam.RegisterApplyResource("monitoring.coreos.com/v1", "Probe", TargetKindMonitoringRule, PermissionCreate, PermissionUpdate)
	iam.RegisterApplyResource("monitoring.coreos.com/v1", "PrometheusRule", TargetKindMonitoringRule, PermissionCreate, PermissionUpdate)
	iam.RegisterApplyResource("monitoring.coreos.com/v1", "ServiceMonitor", TargetKindMonitoringRule, PermissionCreate, PermissionUpdate)
	iam.RegisterApplyResource("monitoring.coreos.com/v1alpha1", "AlertmanagerConfig", TargetKindMonitoringRule, PermissionCreate, PermissionUpdate)
	iam.RegisterApplyResource("nais.io/v1alpha1", "Alerts", TargetKindMonitoringRule, PermissionCreate, PermissionUpdate)
}
