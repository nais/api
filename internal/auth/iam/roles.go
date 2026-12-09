package iam

import (
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/nais/api/internal/slug"
)

type RoleOwnerScope string

const (
	RoleOwnerPredefined RoleOwnerScope = "PREDEFINED"
	RoleOwnerTenant     RoleOwnerScope = "TENANT"
	RoleOwnerTeam       RoleOwnerScope = "TEAM"
)

const (
	RoleCategoryTeamAccess     = "TEAM_ACCESS"
	RoleCategoryAdministration = "ADMINISTRATION"
	RoleCategoryResourceAccess = "RESOURCE_ACCESS"
	RoleCategoryCredentials    = "CREDENTIALS_AND_AUTOMATION"
	RoleCategoryManaged        = "MANAGED_BY_NAIS"
	RoleCategoryCustom         = "CUSTOM"
)

type BindingSource string

const (
	BindingSourceManual            BindingSource = "MANUAL"
	BindingSourceDirectorySync     BindingSource = "DIRECTORY_SYNC"
	BindingSourceLinkedRepository  BindingSource = "LINKED_REPOSITORY"
	BindingSourceBootstrap         BindingSource = "BOOTSTRAP"
	BindingSourceMigrationBackfill BindingSource = "MIGRATION_BACKFILL"
)

var (
	RoleIDTenantAdmin          = uuid.MustParse("00000000-0000-4000-8000-000000000001")
	RoleIDTeamOwner            = uuid.MustParse("00000000-0000-4000-8000-000000000002")
	RoleIDTeamMember           = uuid.MustParse("00000000-0000-4000-8000-000000000003")
	RoleIDGitHubRepository     = uuid.MustParse("00000000-0000-4000-8000-000000000004")
	RoleIDServiceAccountOwner  = uuid.MustParse("00000000-0000-4000-8000-000000000005")
	RoleIDDeployKeyViewer      = uuid.MustParse("00000000-0000-4000-8000-000000000006")
	RoleIDTeamCreator          = uuid.MustParse("00000000-0000-4000-8000-000000000007")
	RoleIDApplicationWriter    = uuid.MustParse("00000000-0000-4000-8000-000000000008")
	RoleIDJobWriter            = uuid.MustParse("00000000-0000-4000-8000-000000000009")
	RoleIDSecretWriter         = uuid.MustParse("00000000-0000-4000-8000-00000000000a")
	RoleIDConfigWriter         = uuid.MustParse("00000000-0000-4000-8000-00000000000b")
	RoleIDPostgresWriter       = uuid.MustParse("00000000-0000-4000-8000-00000000000c")
	RoleIDGrantAdmin           = uuid.MustParse("00000000-0000-4000-8000-00000000000d")
	RoleIDValkeyWriter         = uuid.MustParse("00000000-0000-4000-8000-00000000000e")
	RoleIDOpenSearchWriter     = uuid.MustParse("00000000-0000-4000-8000-00000000000f")
	RoleIDVulnerabilityManager = uuid.MustParse("00000000-0000-4000-8000-000000000010")
	RoleIDSecretValueViewer    = uuid.MustParse("00000000-0000-4000-8000-000000000011")
)

type RoleDefinition struct {
	ID            uuid.UUID
	OwnerScope    RoleOwnerScope
	OwnerTeamSlug *slug.Slug
	Name          string
	Description   string
	Category      string
	Revision      int64
	Permissions   []Permission
}

type predefinedRoleMeta struct {
	id          uuid.UUID
	name        string
	description string
	category    string
}

var predefinedRoleMetadata = []predefinedRoleMeta{
	{
		id:          RoleIDTenantAdmin,
		name:        "Tenant administrator",
		description: "Grants tenant-wide administrative permissions except team-strict sensitive operations.",
		category:    RoleCategoryAdministration,
	},
	{
		id:          RoleIDTeamOwner,
		name:        "Team administration",
		description: "Manages team resources, membership, and access grants. Viewing secret values requires a separate grant.",
		category:    RoleCategoryTeamAccess,
	},
	{
		id:          RoleIDTeamMember,
		name:        "Team resource editing",
		description: "Manages team resources and settings, but not membership, access grants, team deletion, or viewing secret values.",
		category:    RoleCategoryTeamAccess,
	},
	{
		id:          RoleIDGitHubRepository,
		name:        "GitHub repository deployment",
		description: "Grants deployment and resource apply permissions to linked GitHub repositories.",
		category:    RoleCategoryManaged,
	},
	{
		id:          RoleIDServiceAccountOwner,
		name:        "Service account administrator",
		description: "Grants permissions to manage service accounts, tokens, workload bindings, and role assignments.",
		category:    RoleCategoryCredentials,
	},
	{
		id:          RoleIDDeployKeyViewer,
		name:        "Deploy key manager",
		description: "Grants permissions to read and rotate deployment keys.",
		category:    RoleCategoryCredentials,
	},
	{
		id:          RoleIDTeamCreator,
		name:        "Team creator",
		description: "Grants permission to create teams in the tenant.",
		category:    RoleCategoryAdministration,
	},
	{
		id:          RoleIDApplicationWriter,
		name:        "Application editor",
		description: "Grants permissions to create, update, delete, and restart applications.",
		category:    RoleCategoryResourceAccess,
	},
	{
		id:          RoleIDJobWriter,
		name:        "Job editor",
		description: "Grants permissions to create, update, delete, and trigger jobs.",
		category:    RoleCategoryResourceAccess,
	},
	{
		id:          RoleIDSecretWriter,
		name:        "Secret editor",
		description: "Grants permissions to create, update, and delete secrets without reading cleartext values.",
		category:    RoleCategoryResourceAccess,
	},
	{
		id:          RoleIDConfigWriter,
		name:        "Config editor",
		description: "Grants permissions to create, update, and delete Config resources.",
		category:    RoleCategoryResourceAccess,
	},
	{
		id:          RoleIDPostgresWriter,
		name:        "Postgres editor",
		description: "Grants permissions to create, update, and delete Postgres instances.",
		category:    RoleCategoryResourceAccess,
	},
	{
		id:          RoleIDValkeyWriter,
		name:        "Valkey editor",
		description: "Grants permissions to create, update, and delete Valkey instances.",
		category:    RoleCategoryResourceAccess,
	},
	{
		id:          RoleIDOpenSearchWriter,
		name:        "OpenSearch editor",
		description: "Grants permissions to create, update, and delete OpenSearch instances.",
		category:    RoleCategoryResourceAccess,
	},
	{
		id:          RoleIDVulnerabilityManager,
		name:        "Vulnerability manager",
		description: "Grants permission to manage vulnerability suppressions and assessments.",
		category:    RoleCategoryResourceAccess,
	},
	{
		id:          RoleIDGrantAdmin,
		name:        "Grant administrator",
		description: "Manages ordinary IAM bindings at tenant or team scope without granting resource access.",
		category:    RoleCategoryAdministration,
	},
	{
		id:          RoleIDSecretValueViewer,
		name:        "Secret value viewer",
		description: "Grants permission to view cleartext secret values with temporary elevation and an audit reason.",
		category:    RoleCategoryResourceAccess,
	},
}

func PredefinedRoles() []RoleDefinition {
	specs := AllPermissions()

	byRole := make(map[uuid.UUID][]Permission, len(predefinedRoleMetadata))
	for _, spec := range specs {
		if !spec.ExplicitRolesOnly && !spec.applyCompatibilityOnly {
			if spec.SupportsScope(ScopeTenant) {
				byRole[RoleIDTenantAdmin] = append(byRole[RoleIDTenantAdmin], spec.Permission)
			}
			if spec.SupportsScope(ScopeTeam) {
				byRole[RoleIDTeamOwner] = append(byRole[RoleIDTeamOwner], spec.Permission)
			}
		}
		for _, rid := range spec.PredefinedRoleIDs {
			if rid == RoleIDTenantAdmin || rid == RoleIDTeamOwner {
				continue
			}
			byRole[rid] = append(byRole[rid], spec.Permission)
		}
	}

	out := make([]RoleDefinition, 0, len(predefinedRoleMetadata))
	for _, meta := range predefinedRoleMetadata {
		perms := byRole[meta.id]
		slices.Sort(perms)
		out = append(out, RoleDefinition{
			ID:          meta.id,
			OwnerScope:  RoleOwnerPredefined,
			Name:        meta.name,
			Description: meta.description,
			Category:    meta.category,
			Revision:    1,
			Permissions: perms,
		})
	}

	return out
}

func (r *RoleDefinition) grantScopes() []ScopeType {
	switch r.ID {
	case RoleIDTenantAdmin:
		return []ScopeType{ScopeTenant}
	case RoleIDGitHubRepository, RoleIDSecretValueViewer:
		return []ScopeType{ScopeTeam}
	}

	scopes := make([]ScopeType, 0, 2)
	if r.OwnerScope != RoleOwnerTeam && len(grantablePermissions(r, ScopeTenant)) > 0 {
		scopes = append(scopes, ScopeTenant)
	}
	if len(grantablePermissions(r, ScopeTeam)) > 0 {
		scopes = append(scopes, ScopeTeam)
	}
	return scopes
}

func (r *RoleDefinition) manualGrantAllowed() bool {
	return r.ID != RoleIDGitHubRepository
}

func isPredefinedTeamRole(id uuid.UUID) bool {
	return id == RoleIDTeamOwner || id == RoleIDTeamMember
}

func isAdministrativeRole(id uuid.UUID) bool {
	return id == RoleIDGrantAdmin || id == RoleIDTenantAdmin || id == RoleIDTeamOwner
}

func LookupPredefinedRole(id uuid.UUID) (RoleDefinition, bool) {
	for _, r := range PredefinedRoles() {
		if r.ID == id {
			return r, true
		}
	}
	return RoleDefinition{}, false
}

func LookupPredefinedRoleByName(name string) (RoleDefinition, bool) {
	for _, r := range PredefinedRoles() {
		if strings.EqualFold(r.Name, name) {
			return r, true
		}
	}
	return RoleDefinition{}, false
}

const (
	legacyTeamRoleOwner  = "Team owner"
	legacyTeamRoleMember = "Team member"
)

func PredefinedRoleIDForLegacyName(name string) (uuid.UUID, bool) {
	switch name {
	case legacyTeamRoleOwner:
		return RoleIDTeamOwner, true
	case legacyTeamRoleMember:
		return RoleIDTeamMember, true
	case "GitHub repository":
		return RoleIDGitHubRepository, true
	case "Service account owner":
		return RoleIDServiceAccountOwner, true
	case "Deploy key viewer":
		return RoleIDDeployKeyViewer, true
	case "Team creator":
		return RoleIDTeamCreator, true
	default:
		return uuid.Nil, false
	}
}
