package iam

import (
	"cmp"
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

type BindingSource string

const (
	BindingSourceManual            BindingSource = "MANUAL"
	BindingSourceDirectorySync     BindingSource = "DIRECTORY_SYNC"
	BindingSourceLinkedRepository  BindingSource = "LINKED_REPOSITORY"
	BindingSourceBootstrap         BindingSource = "BOOTSTRAP"
	BindingSourceMigrationBackfill BindingSource = "MIGRATION_BACKFILL"
)

var (
	RoleIDTenantAdmin         = uuid.MustParse("00000000-0000-4000-8000-000000000001")
	RoleIDTeamOwner           = uuid.MustParse("00000000-0000-4000-8000-000000000002")
	RoleIDTeamMember          = uuid.MustParse("00000000-0000-4000-8000-000000000003")
	RoleIDGitHubRepository    = uuid.MustParse("00000000-0000-4000-8000-000000000004")
	RoleIDServiceAccountOwner = uuid.MustParse("00000000-0000-4000-8000-000000000005")
	RoleIDDeployKeyViewer     = uuid.MustParse("00000000-0000-4000-8000-000000000006")
	RoleIDTeamCreator         = uuid.MustParse("00000000-0000-4000-8000-000000000007")
	RoleIDApplicationWriter   = uuid.MustParse("00000000-0000-4000-8000-000000000008")
	RoleIDJobWriter           = uuid.MustParse("00000000-0000-4000-8000-000000000009")
	RoleIDSecretWriter        = uuid.MustParse("00000000-0000-4000-8000-00000000000a")
	RoleIDConfigWriter        = uuid.MustParse("00000000-0000-4000-8000-00000000000b")
	RoleIDPostgresWriter      = uuid.MustParse("00000000-0000-4000-8000-00000000000c")
)

type RolePermissionEntry struct {
	Permission  Permission
	AllowUse    bool
	CanDelegate bool
}

type RoleDefinition struct {
	ID            uuid.UUID
	OwnerScope    RoleOwnerScope
	OwnerTeamSlug *slug.Slug
	Name          string
	Description   string
	Revision      int64
	Permissions   []RolePermissionEntry
}

type predefinedRoleMeta struct {
	id          uuid.UUID
	name        string
	description string
}

var predefinedRoleMetadata = []predefinedRoleMeta{
	{
		id:          RoleIDTenantAdmin,
		name:        "Tenant administrator",
		description: "Grants tenant-wide administrative permissions except team-strict sensitive operations.",
	},
	{
		id:          RoleIDTeamOwner,
		name:        "Team owner",
		description: "Grants full team resource, membership, and delegation permissions.",
	},
	{
		id:          RoleIDTeamMember,
		name:        "Team member",
		description: "Grants team workload, data store, secret, and configuration permissions without member or service account administration.",
	},
	{
		id:          RoleIDGitHubRepository,
		name:        "GitHub repository",
		description: "Grants deployment and resource apply permissions to linked GitHub repositories.",
	},
	{
		id:          RoleIDServiceAccountOwner,
		name:        "Service account owner",
		description: "Grants permissions to manage service accounts, tokens, workload bindings, and role assignments.",
	},
	{
		id:          RoleIDDeployKeyViewer,
		name:        "Deploy key viewer",
		description: "Grants permissions to read and rotate deployment keys.",
	},
	{
		id:          RoleIDTeamCreator,
		name:        "Team creator",
		description: "Grants permission to create teams in the tenant.",
	},
	{
		id:          RoleIDApplicationWriter,
		name:        "Application writer",
		description: "Grants permissions to create, update, delete, and restart applications.",
	},
	{
		id:          RoleIDJobWriter,
		name:        "Job writer",
		description: "Grants permissions to create, update, delete, and trigger jobs.",
	},
	{
		id:          RoleIDSecretWriter,
		name:        "Secret writer",
		description: "Grants permissions to create, update, and delete secrets without reading cleartext values.",
	},
	{
		id:          RoleIDConfigWriter,
		name:        "Config writer",
		description: "Grants permissions to create, update, and delete configuration resources.",
	},
	{
		id:          RoleIDPostgresWriter,
		name:        "Postgres writer",
		description: "Grants permissions to create, update, and delete Postgres instances.",
	},
}

func PredefinedRoles() []RoleDefinition {
	specs := AllPermissions()

	byRole := make(map[uuid.UUID][]RolePermissionEntry, len(predefinedRoleMetadata))
	for _, spec := range specs {
		if spec.SupportsScope(ScopeTenant) {
			byRole[RoleIDTenantAdmin] = append(byRole[RoleIDTenantAdmin], RolePermissionEntry{
				Permission:  spec.Permission,
				AllowUse:    true,
				CanDelegate: true,
			})
		} else if spec.SupportsScope(ScopeTeam) {
			// Tenant administrator may delegate team-only permissions to other principals
			// (e.g. assigning a Team owner), but cannot use or self-grant them.
			byRole[RoleIDTenantAdmin] = append(byRole[RoleIDTenantAdmin], RolePermissionEntry{
				Permission:  spec.Permission,
				AllowUse:    false,
				CanDelegate: true,
			})
		}
		if spec.SupportsScope(ScopeTeam) {
			byRole[RoleIDTeamOwner] = append(byRole[RoleIDTeamOwner], RolePermissionEntry{
				Permission:  spec.Permission,
				AllowUse:    true,
				CanDelegate: true,
			})
		}
		for _, rid := range spec.PredefinedRoleIDs {
			if rid == RoleIDTenantAdmin || rid == RoleIDTeamOwner {
				continue
			}
			byRole[rid] = append(byRole[rid], RolePermissionEntry{
				Permission:  spec.Permission,
				AllowUse:    true,
				CanDelegate: false,
			})
		}
	}

	out := make([]RoleDefinition, 0, len(predefinedRoleMetadata))
	for _, meta := range predefinedRoleMetadata {
		perms := byRole[meta.id]
		slices.SortFunc(perms, func(a, b RolePermissionEntry) int {
			return cmp.Compare(a.Permission, b.Permission)
		})
		out = append(out, RoleDefinition{
			ID:          meta.id,
			OwnerScope:  RoleOwnerPredefined,
			Name:        meta.name,
			Description: meta.description,
			Revision:    1,
			Permissions: perms,
		})
	}
	return out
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

func PredefinedRoleIDForLegacyName(name string) (uuid.UUID, bool) {
	switch name {
	case "Team owner":
		return RoleIDTeamOwner, true
	case "Team member":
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
