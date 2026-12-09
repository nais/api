package iam

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/slug"
)

type accessIdent int

const (
	accessPermissionIdent accessIdent = iota
	accessRoleIdent
	accessGrantIdent
	accessGrantSubjectIdent
)

func init() {
	ident.RegisterIdentType(accessPermissionIdent, "IAP", getAccessPermission)
	ident.RegisterIdentType(accessRoleIdent, "IAR", GetAccessRole)
	ident.RegisterIdentType(accessGrantIdent, "IAG", GetAccessGrant)
	ident.RegisterIdentType(accessGrantSubjectIdent, "IAS", GetAccessGrantSubject)
}

type (
	AccessPermissionConnection = pagination.Connection[*AccessPermission]
	AccessPermissionEdge       = pagination.Edge[*AccessPermission]
	AccessRoleConnection       = pagination.Connection[*AccessRole]
	AccessRoleEdge             = pagination.Edge[*AccessRole]
	AccessGrantEdge            = pagination.Edge[*AccessGrant]
)

type AccessGrantConnection struct {
	*pagination.Connection[*AccessGrant]
	Revision *string
}

type UserAccessGrantsFilter struct {
	TeamSlug *slug.Slug
}

type ServiceAccountAccessGrantsFilter struct {
	TeamSlug *slug.Slug
}

type AccessRoleFilter struct {
	TeamSlug   *slug.Slug
	GrantScope *ScopeType
	ManualOnly *bool
}

type AccessGrantFilter struct {
	Audience          *AccessGrantAudience
	TeamSlug          *slug.Slug
	Scope             *ScopeType
	IncludeHistorical *bool
}

type CreateAccessRoleInput struct {
	TeamSlug    *slug.Slug
	Name        string
	Description string
	Permissions []string
}

type CreateAccessRolePayload struct {
	Role *AccessRole
}

type UpdateAccessRoleInput struct {
	RoleID      ident.Ident
	Name        *string
	Description *string
	Permissions []string
}

type UpdateAccessRolePayload struct {
	Role *AccessRole
}

type DeleteAccessRoleInput struct {
	RoleID ident.Ident
}

type DeleteAccessRolePayload struct {
	DeletedID ident.Ident
}

type SetAccessGrantsInput struct {
	RecipientID      *ident.Ident
	Audience         *AccessGrantAudience
	TeamSlug         *slug.Slug
	ExpectedRevision string
	Grants           []*AccessGrantSelectionInput
	RevokeReason     *string
}

type AccessGrantSelectionInput struct {
	GrantID   *ident.Ident
	RoleID    ident.Ident
	Condition *string
	ExpiresAt *time.Time
}

func (i *AccessGrantSelectionInput) DesiredGrant() (DesiredGrant, error) {
	roleID, err := parseAccessID(i.RoleID, accessRoleIdent)
	if err != nil {
		return DesiredGrant{}, err
	}
	desired := DesiredGrant{RoleID: roleID, Condition: i.Condition, ExpiresAt: i.ExpiresAt}
	if i.GrantID != nil {
		grantID, err := parseAccessID(*i.GrantID, accessGrantIdent)
		if err != nil {
			return DesiredGrant{}, err
		}
		desired.BindingID = &grantID
	}
	return desired, nil
}

type AccessGrantRecipient interface {
	IsAccessGrantRecipient()
}

type SetAccessGrantsPayload struct {
	Recipient AccessGrantRecipient
	Audience  *AccessGrantAudience
	Result    *RecipientGrants
}

func (p *SetAccessGrantsPayload) Grants(first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*AccessGrantConnection, error) {
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}
	return p.Result.Connection(page), nil
}

type AccessPermission struct {
	Name              string
	Description       string
	TargetKind        string
	TenantScope       bool
	TeamScope         bool
	CustomRoleAllowed bool
}

func (*AccessPermission) IsNode() {}

func (p *AccessPermission) ID() ident.Ident {
	return ident.NewIdent(accessPermissionIdent, p.Name)
}

func toAccessPermission(spec PermissionSpec) *AccessPermission {
	return &AccessPermission{
		Name:              string(spec.Permission),
		Description:       spec.Description,
		TargetKind:        string(spec.TargetKind),
		TenantScope:       spec.SupportsScope(ScopeTenant),
		TeamScope:         spec.SupportsScope(ScopeTeam),
		CustomRoleAllowed: !isGrantManagementPermission(spec.Permission),
	}
}

func getAccessPermission(_ context.Context, id ident.Ident) (*AccessPermission, error) {
	spec, ok := LookupPermission(Permission(id.ID))
	if !ok {
		return nil, apierror.ErrNotFound
	}
	return toAccessPermission(spec), nil
}

func ListAccessPermissions(page *pagination.Pagination) *AccessPermissionConnection {
	specs := slices.DeleteFunc(AllPermissions(), func(spec PermissionSpec) bool {
		return spec.applyCompatibilityOnly
	})
	return pagination.NewConvertConnection(pagination.Slice(specs, page), page, len(specs), toAccessPermission)
}

type AccessRole struct {
	*RoleDefinition
}

func (*AccessRole) IsNode() {}

func (r *AccessRole) ID() ident.Ident {
	return ident.NewIdent(accessRoleIdent, r.RoleDefinition.ID.String())
}

func (r *AccessRole) Predefined() bool {
	return r.OwnerScope == RoleOwnerPredefined
}

func (r *AccessRole) Permissions() []string {
	return permissionNames(r.RoleDefinition.Permissions)
}

func (r *AccessRole) Category() string {
	if !r.Predefined() {
		return RoleCategoryCustom
	}
	return r.RoleDefinition.Category
}

func (r *AccessRole) GrantScopes() []ScopeType {
	return r.RoleDefinition.grantScopes()
}

func (r *AccessRole) ManualGrantAllowed() bool {
	return r.RoleDefinition.manualGrantAllowed()
}

func (s ScopeType) MarshalGQL(w io.Writer) {
	_, _ = io.WriteString(w, strconv.Quote(string(s)))
}

func (s *ScopeType) UnmarshalGQL(v any) error {
	if scope, ok := v.(string); ok {
		switch ScopeType(scope) {
		case ScopeTenant, ScopeTeam:
			*s = ScopeType(scope)
			return nil
		}
	}
	return fmt.Errorf("%v is not a valid AccessGrantScope", v)
}

func GetAccessRole(ctx context.Context, id ident.Ident) (*AccessRole, error) {
	roleID, err := parseAccessID(id, accessRoleIdent)
	if err != nil {
		return nil, err
	}
	actor, err := PrincipalFromContext(ctx)
	if err != nil {
		return nil, err
	}
	role, err := GetRole(ctx, roleID)
	if errors.Is(err, ErrRoleNotFound) {
		return nil, apierror.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if role.OwnerScope == RoleOwnerTeam {
		if err := AuthorizeBindingRead(ctx, actor, ScopeTeam, role.OwnerTeamSlug); errors.Is(err, ErrPermissionDenied) {
			return nil, apierror.ErrNotFound
		} else if err != nil {
			return nil, err
		}
	}
	return &AccessRole{RoleDefinition: role}, nil
}

func ListAccessRoles(ctx context.Context, actor Principal, filter *AccessRoleFilter, page *pagination.Pagination) (*AccessRoleConnection, error) {
	if filter == nil {
		filter = &AccessRoleFilter{}
	}
	team := filter.TeamSlug
	scope := AccessScope(nil, team)
	if err := AuthorizeBindingRead(ctx, actor, scope, team); err != nil {
		return nil, err
	}
	roles, err := ListVisibleRoles(ctx, team)
	if err != nil {
		return nil, err
	}
	manualOnly := filter.ManualOnly != nil && *filter.ManualOnly
	if filter.GrantScope != nil || manualOnly {
		roles = slices.DeleteFunc(roles, func(role RoleDefinition) bool {
			return (manualOnly && !role.manualGrantAllowed()) ||
				(filter.GrantScope != nil && !slices.Contains(role.grantScopes(), *filter.GrantScope))
		})
	}
	return pagination.NewConvertConnection(pagination.Slice(roles, page), page, len(roles), func(role RoleDefinition) *AccessRole {
		return &AccessRole{RoleDefinition: &role}
	}), nil
}

type AccessGrant struct {
	*Binding
}

type AccessGrantAssignmentSource string

const (
	AccessGrantAssignmentSourceDirect         AccessGrantAssignmentSource = "DIRECT"
	AccessGrantAssignmentSourceTeamMembership AccessGrantAssignmentSource = "TEAM_MEMBERSHIP"
	AccessGrantAssignmentSourceManaged        AccessGrantAssignmentSource = "MANAGED"
)

func (s AccessGrantAssignmentSource) MarshalGQL(w io.Writer) {
	_, _ = io.WriteString(w, strconv.Quote(string(s)))
}

func (g *AccessGrant) AssignmentSource() AccessGrantAssignmentSource {
	if g.editable() {
		return AccessGrantAssignmentSourceDirect
	}
	audience := AccessGrantAudience(g.PrincipalKind)
	if g.Source == BindingSourceBootstrap && (audience == AudienceTeamOwners || audience == AudienceTeamMembers) {
		return AccessGrantAssignmentSourceTeamMembership
	}
	return AccessGrantAssignmentSourceManaged
}

func (*AccessGrant) IsNode() {}

func (g *AccessGrant) ID() ident.Ident {
	return ident.NewIdent(accessGrantIdent, g.Binding.ID.String())
}

func (g *AccessGrant) RoleID() ident.Ident {
	return ident.NewIdent(accessRoleIdent, g.Binding.RoleID.String())
}

func (g *AccessGrant) Audience() *AccessGrantAudience {
	a := AccessGrantAudience(g.PrincipalKind)
	if a.valid() {
		return &a
	}
	return nil
}

func (g *AccessGrant) RepositoryName() *string { return g.GitHubRepositoryName }
func (g *AccessGrant) TeamSlug() *slug.Slug    { return g.ScopeTeamSlug }
func (g *AccessGrant) Scope() ScopeType        { return g.Binding.ScopeType }
func (g *AccessGrant) Condition() *string      { return g.ConditionCEL }
func (g *AccessGrant) Managed() bool           { return !g.editable() }
func GetAccessGrant(ctx context.Context, id ident.Ident) (*AccessGrant, error) {
	bindingID, err := parseAccessID(id, accessGrantIdent)
	if err != nil {
		return nil, err
	}
	actor, err := PrincipalFromContext(ctx)
	if err != nil {
		return nil, err
	}
	q, err := db(ctx)
	if err != nil {
		return nil, err
	}
	row, err := q.GetBindingByID(ctx, bindingID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apierror.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	historical := row.RevokedAt.Valid || (row.ExpiresAt.Valid && !nowUTC(ctx).Before(row.ExpiresAt.Time))
	if err := authorizeBindingRead(ctx, actor, ScopeType(row.ScopeType), row.ScopeTeamSlug, historical); errors.Is(err, ErrPermissionDenied) {
		return nil, apierror.ErrNotFound
	} else if err != nil {
		return nil, err
	}
	return &AccessGrant{Binding: toBindingModel(row)}, nil
}

func ListAccessGrants(ctx context.Context, actor Principal, filter *AccessGrantFilter, page *pagination.Pagination) (*AccessGrantConnection, error) {
	if filter == nil {
		filter = &AccessGrantFilter{}
	}
	team := filter.TeamSlug
	historical := filter.IncludeHistorical != nil && *filter.IncludeHistorical
	scope := AccessScope(filter.Scope, team)
	if filter.Audience != nil {
		recipient := RecipientGrantScope{Audience: *filter.Audience, Team: team, Scope: scope}
		if !historical {
			grants, err := ListRecipientGrants(ctx, actor, recipient)
			if err != nil {
				return nil, err
			}
			return grants.Connection(page), nil
		}
		if err := authorizeBindingRead(ctx, actor, scope, team, true); err != nil {
			return nil, err
		}
		params, _, err := recipient.params()
		if err != nil {
			return nil, err
		}
		params.IncludeHistorical = true
		grants, err := listBindings(ctx, params)
		if err != nil {
			return nil, err
		}
		return accessGrantConnection(grants, page, nil), nil
	}
	grants, err := ListBindings(ctx, actor, scope, team, historical)
	if err != nil {
		return nil, err
	}
	return accessGrantConnection(grants, page, nil), nil
}

func (r *RecipientGrants) Connection(page *pagination.Pagination) *AccessGrantConnection {
	return accessGrantConnection(r.Bindings, page, &r.Revision)
}

func accessGrantConnection(grants []*Binding, page *pagination.Pagination, revision *string) *AccessGrantConnection {
	connection := pagination.NewConvertConnection(pagination.Slice(grants, page), page, len(grants), func(binding *Binding) *AccessGrant {
		return &AccessGrant{Binding: binding}
	})
	return &AccessGrantConnection{Connection: connection, Revision: revision}
}

func AccessScope(scope *ScopeType, team *slug.Slug) ScopeType {
	if scope != nil {
		return *scope
	}
	if team != nil {
		return ScopeTeam
	}
	return ScopeTenant
}

func parseAccessID(id ident.Ident, kind accessIdent) (uuid.UUID, error) {
	if id.Type != ident.NewIdent(kind).Type {
		return uuid.Nil, apierror.ErrNotFound
	}
	uid, err := uuid.Parse(id.ID)
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: invalid access identifier", ErrInvalidTarget)
	}
	return uid, nil
}

func permissionNames(permissions []Permission) []string {
	names := make([]string, len(permissions))
	for i, permission := range permissions {
		names[i] = string(permission)
	}
	return names
}
