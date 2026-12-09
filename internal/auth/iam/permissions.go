package iam

import (
	"cmp"
	"fmt"
	"slices"
	"sync"

	"github.com/google/uuid"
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
	TargetKindTenant             TargetKind = "Tenant"
	TargetKindRole               TargetKind = "Role"
	TargetKindRoleBinding        TargetKind = "RoleBinding"
	TargetKindKubernetesResource TargetKind = "KubernetesResource"
)

type OpenPolicyDecision string

const (
	OpenPolicyNone                     OpenPolicyDecision = ""
	OpenPolicySensitiveAdminAccess     OpenPolicyDecision = "SENSITIVE_ADMIN_ACCESS"
	OpenPolicyRepoLockDeleteUnowned    OpenPolicyDecision = "REPO_LOCK_FIRST_DELETE_ON_UNOWNED"
	OpenPolicyClusterScopedApplyTarget OpenPolicyDecision = "CLUSTER_SCOPED_APPLY_DOWNSTREAM_RBAC"
)

type Permission string

const PermissionKubernetesResourcesApply Permission = "k8s_resources.apply"

type PermissionSpec struct {
	Permission             Permission
	Description            string
	TargetKind             TargetKind
	AllowedScopes          []ScopeType
	AllowedPrincipals      []PrincipalKind
	SupportsEnvAttr        bool
	SupportsLabelsAttr     bool
	TwoStateUpdate         bool
	ExistingResource       bool
	creation               bool
	IndirectPower          string
	OpenPolicy             OpenPolicyDecision
	PredefinedRoleIDs      []uuid.UUID
	ExplicitRolesOnly      bool
	LegacyAuthzNames       []string
	applyCompatibilityOnly bool
}

func (p PermissionSpec) SupportsScope(s ScopeType) bool {
	return slices.Contains(p.AllowedScopes, s)
}

func (p PermissionSpec) AllowsPrincipal(kind PrincipalKind) bool {
	return slices.Contains(p.AllowedPrincipals, kind)
}

type ActionOption func(*PermissionSpec)

func Action(perm Permission, description string, opts ...ActionOption) PermissionSpec {
	spec := PermissionSpec{
		Permission:        perm,
		Description:       description,
		AllowedScopes:     []ScopeType{ScopeTenant, ScopeTeam},
		AllowedPrincipals: []PrincipalKind{PrincipalUser, PrincipalServiceAccount, PrincipalGitHubRepository},
	}
	for _, opt := range opts {
		opt(&spec)
	}
	return spec
}

func TenantOnly() ActionOption {
	return func(s *PermissionSpec) {
		s.AllowedScopes = []ScopeType{ScopeTenant}
	}
}

func TeamOnly() ActionOption {
	return func(s *PermissionSpec) {
		s.AllowedScopes = []ScopeType{ScopeTeam}
	}
}

func HumanOnly() ActionOption {
	return func(s *PermissionSpec) {
		s.AllowedPrincipals = []PrincipalKind{PrincipalUser}
	}
}

func HumanAndServiceAccount() ActionOption {
	return func(s *PermissionSpec) {
		s.AllowedPrincipals = []PrincipalKind{PrincipalUser, PrincipalServiceAccount}
	}
}

func OnEnv() ActionOption {
	return func(s *PermissionSpec) {
		s.SupportsEnvAttr = true
	}
}

func OnLabels() ActionOption {
	return func(s *PermissionSpec) {
		s.SupportsLabelsAttr = true
	}
}

func TwoState() ActionOption {
	return func(s *PermissionSpec) {
		s.TwoStateUpdate = true
	}
}

// OnExistingResource tells preflight to resolve persisted attributes instead of
// treating coordinates as a prospective resource.
func OnExistingResource() ActionOption {
	return func(s *PermissionSpec) { s.ExistingResource = true }
}

func ForResourceCreation() ActionOption {
	return func(s *PermissionSpec) { s.creation = true }
}

func Indirect(note string) ActionOption {
	return func(s *PermissionSpec) {
		s.IndirectPower = note
	}
}

func WithOpenPolicy(p OpenPolicyDecision) ActionOption {
	return func(s *PermissionSpec) {
		s.OpenPolicy = p
	}
}

func GrantTo(roleIDs ...uuid.UUID) ActionOption {
	return func(s *PermissionSpec) {
		s.PredefinedRoleIDs = append(s.PredefinedRoleIDs, roleIDs...)
	}
}

// ExplicitRolesOnly omits the permission from implicit umbrella roles.
func ExplicitRolesOnly() ActionOption {
	return func(s *PermissionSpec) { s.ExplicitRolesOnly = true }
}

func LegacyAuthz(names ...string) ActionOption {
	return func(s *PermissionSpec) {
		s.LegacyAuthzNames = append(s.LegacyAuthzNames, names...)
	}
}

// ApplyCompatibilityOnly keeps an apply-only permission usable by existing and
// narrow roles without listing it as a choice for new custom roles.
func ApplyCompatibilityOnly() ActionOption {
	return func(s *PermissionSpec) { s.applyCompatibilityOnly = true }
}

type ApplyResourceKey struct {
	APIVersion string
	Kind       string
}

type ApplyResourcePolicy struct {
	Resource         ApplyResourceKey
	TargetKind       TargetKind
	CreatePermission Permission
	UpdatePermission Permission
	ClusterScopedK8s bool
	IndirectPower    string
	OpenPolicy       OpenPolicyDecision
	sharedPermission bool
}

func (p ApplyResourcePolicy) PermissionsForWrite(update bool) (permission, fallback Permission) {
	specific := p.CreatePermission
	if update {
		specific = p.UpdatePermission
	}
	if p.sharedPermission {
		return PermissionKubernetesResourcesApply, specific
	}
	return specific, ""
}

type ApplyOption func(*ApplyResourcePolicy)

func ClusterScopedK8s() ApplyOption {
	return func(p *ApplyResourcePolicy) {
		p.ClusterScopedK8s = true
	}
}

func ApplyIndirect(note string) ApplyOption {
	return func(p *ApplyResourcePolicy) {
		p.IndirectPower = note
	}
}

func ApplyOpenPolicy(d OpenPolicyDecision) ApplyOption {
	return func(p *ApplyResourcePolicy) {
		p.OpenPolicy = d
	}
}

var (
	registryMu            sync.RWMutex
	registeredPermissions = map[Permission]PermissionSpec{}
	registeredApply       = map[ApplyResourceKey]ApplyResourcePolicy{}
	knownNoopLegacyAuthz  = []string{
		"activity_logs:read",
		"service_accounts:read",
		"teams:secrets:read",
		"teams:secrets:list",
		"teams:elevations:create",
	}
)

func init() {
	RegisterPermissions(TargetKindKubernetesResource,
		Action(PermissionKubernetesResourcesApply,
			"Apply Kubernetes resources: create or update allowlisted manifests, excluding identities, credential resources, and access policies.",
			OnEnv(), OnLabels(), GrantTo(RoleIDTeamMember, RoleIDGitHubRepository)),
	)
}

func RegisterPermissions(targetKind TargetKind, specs ...PermissionSpec) {
	if targetKind == "" {
		panic("iam.RegisterPermissions: targetKind must not be empty")
	}
	registryMu.Lock()
	defer registryMu.Unlock()

	for _, spec := range specs {
		if spec.Permission == "" {
			panic("iam.RegisterPermissions: permission must not be empty")
		}
		if spec.Description == "" {
			panic(fmt.Sprintf("iam.RegisterPermissions(%q): description must not be empty", spec.Permission))
		}
		if _, exists := registeredPermissions[spec.Permission]; exists {
			panic(fmt.Sprintf("iam.RegisterPermissions: duplicate permission %q", spec.Permission))
		}
		spec.TargetKind = targetKind
		spec.AllowedScopes = slices.Clone(spec.AllowedScopes)
		spec.AllowedPrincipals = slices.Clone(spec.AllowedPrincipals)
		spec.PredefinedRoleIDs = slices.Clone(spec.PredefinedRoleIDs)
		spec.LegacyAuthzNames = slices.Clone(spec.LegacyAuthzNames)
		registeredPermissions[spec.Permission] = spec
	}
}

func RegisterApplyResource(apiVersion, kind string, targetKind TargetKind, createPerm, updatePerm Permission, opts ...ApplyOption) {
	registerApplyResource(apiVersion, kind, targetKind, createPerm, updatePerm, false, opts)
}

// RegisterSharedApplyResource opts an ordinary kind into the shared permission.
// Nonempty fallback permissions remain valid only for their original kind and action.
func RegisterSharedApplyResource(apiVersion, kind string, targetKind TargetKind, createPerm, updatePerm Permission) {
	registerApplyResource(apiVersion, kind, targetKind, createPerm, updatePerm, true, nil)
}

func registerApplyResource(apiVersion, kind string, targetKind TargetKind, createPerm, updatePerm Permission, sharedPermission bool, opts []ApplyOption) {
	if apiVersion == "" || kind == "" || targetKind == "" {
		panic("iam.RegisterApplyResource: apiVersion, kind, and targetKind must not be empty")
	}
	key := ApplyResourceKey{APIVersion: apiVersion, Kind: kind}

	registryMu.Lock()
	defer registryMu.Unlock()

	if _, exists := registeredApply[key]; exists {
		panic(fmt.Sprintf("iam.RegisterApplyResource: duplicate resource %s/%s", apiVersion, kind))
	}
	pol := ApplyResourcePolicy{
		Resource:         key,
		TargetKind:       targetKind,
		CreatePermission: createPerm,
		UpdatePermission: updatePerm,
		sharedPermission: sharedPermission,
	}
	for _, opt := range opts {
		opt(&pol)
	}
	registeredApply[key] = pol
}

func LookupPermission(p Permission) (PermissionSpec, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	spec, ok := registeredPermissions[p]
	return spec, ok
}

func AllPermissions() []PermissionSpec {
	registryMu.RLock()
	out := make([]PermissionSpec, 0, len(registeredPermissions))
	for _, spec := range registeredPermissions {
		out = append(out, spec)
	}
	registryMu.RUnlock()

	slices.SortFunc(out, func(a, b PermissionSpec) int {
		return cmp.Compare(a.Permission, b.Permission)
	})
	return out
}

func LookupApplyPolicy(apiVersion, kind string) (ApplyResourcePolicy, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	pol, ok := registeredApply[ApplyResourceKey{APIVersion: apiVersion, Kind: kind}]
	return pol, ok
}

func ApplyPolicies() []ApplyResourcePolicy {
	registryMu.RLock()
	out := make([]ApplyResourcePolicy, 0, len(registeredApply))
	for _, pol := range registeredApply {
		out = append(out, pol)
	}
	registryMu.RUnlock()

	slices.SortFunc(out, func(a, b ApplyResourcePolicy) int {
		if c := cmp.Compare(a.Resource.APIVersion, b.Resource.APIVersion); c != 0 {
			return c
		}
		return cmp.Compare(a.Resource.Kind, b.Resource.Kind)
	})
	return out
}

func LegacyAuthorizationPermissions() map[string][]Permission {
	specs := AllPermissions()
	applyPols := ApplyPolicies()

	out := make(map[string][]Permission)
	for _, noop := range knownNoopLegacyAuthz {
		out[noop] = []Permission{}
	}

	addUnique := func(legacy string, perm Permission) {
		if !slices.Contains(out[legacy], perm) {
			out[legacy] = append(out[legacy], perm)
		}
	}

	for _, spec := range specs {
		for _, legacy := range spec.LegacyAuthzNames {
			addUnique(legacy, spec.Permission)
		}
	}

	for _, pol := range applyPols {
		create, _ := pol.PermissionsForWrite(false)
		update, _ := pol.PermissionsForWrite(true)
		addUnique("k8s_resources:apply", create)
		addUnique("k8s_resources:apply", update)
	}

	for k := range out {
		slices.Sort(out[k])
	}
	return out
}
