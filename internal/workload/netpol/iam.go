package netpol

import "github.com/nais/api/internal/auth/iam"

const (
	TargetKindNetworkResource iam.TargetKind = "NetworkResource"

	PermissionCreate iam.Permission = "network_resources.create"
	PermissionUpdate iam.Permission = "network_resources.update"
)

func init() {
	iam.RegisterPermissions(
		TargetKindNetworkResource,
		iam.Action(PermissionCreate, "Create Ingress, NetworkPolicy, Service, and Endpoints resources.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.ApplyCompatibilityOnly()),
		iam.Action(PermissionUpdate, "Update Ingress, NetworkPolicy, Service, and Endpoints resources.",
			iam.OnEnv(),
			iam.OnLabels(),
			iam.TwoState(),
			iam.ApplyCompatibilityOnly()),
	)

	iam.RegisterSharedApplyResource("networking.k8s.io/v1", "Ingress", TargetKindNetworkResource, PermissionCreate, PermissionUpdate)
	iam.RegisterSharedApplyResource("networking.k8s.io/v1", "NetworkPolicy", TargetKindNetworkResource, PermissionCreate, PermissionUpdate)
	iam.RegisterSharedApplyResource("v1", "Endpoints", TargetKindNetworkResource, PermissionCreate, PermissionUpdate)
	iam.RegisterSharedApplyResource("v1", "Service", TargetKindNetworkResource, PermissionCreate, PermissionUpdate)
}
