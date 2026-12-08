package iam

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nais/api/internal/auth/iam/iamsql"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/slug"
)

type AccessGrantSubjectType string

const (
	SubjectUser           AccessGrantSubjectType = "USER"
	SubjectServiceAccount AccessGrantSubjectType = "SERVICE_ACCOUNT"
	SubjectGroup          AccessGrantSubjectType = "GROUP"
	SubjectRepository     AccessGrantSubjectType = "REPOSITORY"
)

var accessGrantSubjectTypes = []AccessGrantSubjectType{SubjectUser, SubjectServiceAccount, SubjectGroup, SubjectRepository}

func (t AccessGrantSubjectType) MarshalGQL(w io.Writer) {
	_, _ = io.WriteString(w, strconv.Quote(string(t)))
}

func (t *AccessGrantSubjectType) UnmarshalGQL(v any) error {
	value, ok := v.(string)
	if !ok || !slices.Contains(accessGrantSubjectTypes, AccessGrantSubjectType(value)) {
		return fmt.Errorf("invalid access grant recipient type: %v", v)
	}
	*t = AccessGrantSubjectType(value)
	return nil
}

func (s *AccessGrantSubject) subjectType() AccessGrantSubjectType {
	switch s.bindings[0].PrincipalKind {
	case PrincipalUser:
		return SubjectUser
	case PrincipalServiceAccount:
		return SubjectServiceAccount
	case PrincipalGitHubRepository:
		return SubjectRepository
	default:
		return SubjectGroup
	}
}

type AccessGrantSubjectFilter struct {
	Search         *string
	RecipientType  *AccessGrantSubjectType
	RecipientTypes []AccessGrantSubjectType
	RoleID         *ident.Ident
	RoleIDs        []ident.Ident
	Managed        *bool
	Conditional    *bool
	ExpiresBefore  *time.Time
}

type accessGrantSubjectFilter struct {
	AccessGrantSubjectFilter
	roleIDs      map[uuid.UUID]struct{}
	legacyRoleID *uuid.UUID
	excluded     map[ident.Ident]bool
}

func prepareAccessGrantSubjectFilter(ctx context.Context, team slug.Slug, subjects []*AccessGrantSubject, input *AccessGrantSubjectFilter) (accessGrantSubjectFilter, error) {
	var filter accessGrantSubjectFilter
	if input == nil {
		return filter, nil
	}
	filter.AccessGrantSubjectFilter = *input
	filter.roleIDs = make(map[uuid.UUID]struct{}, len(input.RoleIDs))
	for _, id := range input.RoleIDs {
		roleID, err := parseAccessID(id, accessRoleIdent)
		if err != nil {
			return filter, err
		}
		filter.roleIDs[roleID] = struct{}{}
	}
	if input.RoleID != nil {
		roleID, err := parseAccessID(*input.RoleID, accessRoleIdent)
		if err != nil {
			return filter, err
		}
		filter.roleIDs[roleID] = struct{}{}
		filter.legacyRoleID = &roleID
	}
	if input.Search != nil {
		search := strings.TrimSpace(*input.Search)
		if search != "" {
			excluded, err := recipientsExcludedBySearch(ctx, team, subjects, search)
			if err != nil {
				return filter, err
			}
			filter.excluded = excluded
		}
	}
	return filter, nil
}

func recipientsExcludedBySearch(ctx context.Context, team slug.Slug, subjects []*AccessGrantSubject, search string) (map[ident.Ident]bool, error) {
	params := iamsql.MatchAccessGrantRecipientSearchParams{Search: search}
	excluded := make(map[ident.Ident]bool)
	for _, subject := range subjects {
		binding := subject.bindings[0]
		switch {
		case binding.UserID != nil:
			params.UserIds = append(params.UserIds, *binding.UserID)
			excluded[subject.id] = true
		case binding.ServiceAccountID != nil:
			params.ServiceAccountIds = append(params.ServiceAccountIds, *binding.ServiceAccountID)
			excluded[subject.id] = true
		default:
			var name string
			if audience := subject.Audience(); audience != nil {
				name = audience.label()
			} else if repository := subject.RepositoryName(); repository != nil {
				name = *repository
			}
			excluded[subject.id] = !containsFold(name, search)
		}
	}
	if len(params.UserIds)+len(params.ServiceAccountIds) == 0 {
		return excluded, nil
	}
	q, err := db(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := q.MatchAccessGrantRecipientSearch(ctx, params)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		delete(excluded, ident.NewIdent(accessGrantSubjectIdent, team.String(), row.PrincipalKind, row.ID.String()))
	}
	return excluded, nil
}

func containsFold(value, needle string) bool {
	return strings.Contains(strings.ToLower(value), strings.ToLower(needle))
}

func (f accessGrantSubjectFilter) matchesTerms(binding *Binding) bool {
	return (f.Conditional == nil || *f.Conditional == (binding.ConditionCEL != nil)) &&
		(f.ExpiresBefore == nil || (binding.ExpiresAt != nil && !binding.ExpiresAt.After(*f.ExpiresBefore)))
}

func (f accessGrantSubjectFilter) matchesType(kind AccessGrantSubjectType) bool {
	if f.RecipientType != nil && *f.RecipientType == kind {
		return true
	}
	return (f.RecipientType == nil && len(f.RecipientTypes) == 0) || slices.Contains(f.RecipientTypes, kind)
}

func (f accessGrantSubjectFilter) matchesRole(binding *Binding) bool {
	_, matches := f.roleIDs[binding.RoleID]
	return len(f.roleIDs) == 0 || matches
}

func (f accessGrantSubjectFilter) matchesSource(binding *Binding) bool {
	return f.Managed == nil || *f.Managed == !binding.editable()
}

type AccessGrantSubjectConnection struct {
	*pagination.Connection[*AccessGrantSubject]
	team     slug.Slug
	subjects []*AccessGrantSubject
	filter   accessGrantSubjectFilter
}

func accessGrantSubjectConnection(team slug.Slug, subjects []*AccessGrantSubject, filter accessGrantSubjectFilter, page *pagination.Pagination) *AccessGrantSubjectConnection {
	matches := make([]*AccessGrantSubject, 0, len(subjects))
	for _, subject := range subjects {
		if filter.excluded[subject.id] || !filter.matchesType(subject.subjectType()) {
			continue
		}
		if slices.ContainsFunc(subject.bindings, func(binding *Binding) bool {
			return filter.matchesTerms(binding) && filter.matchesRole(binding) && filter.matchesSource(binding)
		}) {
			matches = append(matches, subject)
		}
	}
	return &AccessGrantSubjectConnection{
		Connection: pagination.NewConnection(pagination.Slice(matches, page), page, len(matches)),
		team:       team,
		subjects:   subjects,
		filter:     filter,
	}
}

type AccessGrantSubjectFacets struct {
	RecipientTypes []AccessGrantSubjectTypeFacet
	Managed        []model.BooleanFacetItem
	SelectedRole   *AccessGrantRoleFacet
	roles          []*AccessGrantRoleFacet
	selectedRoles  []*AccessGrantRoleFacet
}

type AccessGrantSubjectTypeFacet struct {
	Value AccessGrantSubjectType
	Count int
}

type AccessGrantRoleFacet struct {
	RoleID ident.Ident
	Name   string
	Count  int
}

type AccessGrantRoleFacetFilter struct {
	Search       *string
	SelectedOnly *bool
}

type (
	AccessGrantRoleFacetConnection = pagination.Connection[*AccessGrantRoleFacet]
	AccessGrantRoleFacetEdge       = pagination.Edge[*AccessGrantRoleFacet]
)

func (f *AccessGrantSubjectFacets) Roles(filter *AccessGrantRoleFacetFilter, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*AccessGrantRoleFacetConnection, error) {
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}
	options := f.roles
	if filter != nil {
		if filter.SelectedOnly != nil && *filter.SelectedOnly {
			options = f.selectedRoles
		}
		if filter.Search != nil {
			if search := strings.TrimSpace(*filter.Search); search != "" {
				options = slices.DeleteFunc(slices.Clone(options), func(role *AccessGrantRoleFacet) bool {
					return !containsFold(role.Name, search)
				})
			}
		}
	}
	return pagination.NewConnection(pagination.Slice(options, page), page, len(options)), nil
}

func (c *AccessGrantSubjectConnection) Facets(ctx context.Context) (*AccessGrantSubjectFacets, error) {
	types, sources, roleCounts := countAccessGrantSubjectFacets(c.subjects, c.filter)
	facets := &AccessGrantSubjectFacets{
		Managed: []model.BooleanFacetItem{{Value: false, Count: sources[false]}, {Value: true, Count: sources[true]}},
	}
	for _, kind := range accessGrantSubjectTypes {
		facets.RecipientTypes = append(facets.RecipientTypes, AccessGrantSubjectTypeFacet{Value: kind, Count: types[kind]})
	}
	if len(roleCounts) == 0 && len(c.filter.roleIDs) == 0 {
		return facets, nil
	}

	roles, err := ListVisibleRoles(ctx, &c.team)
	if err != nil {
		return nil, err
	}
	names := make(map[uuid.UUID]string, len(roles))
	for _, role := range roles {
		names[role.ID] = role.Name
	}
	option := func(id uuid.UUID, count int) *AccessGrantRoleFacet {
		name := names[id]
		if name == "" {
			name = "Role unavailable"
		}
		return &AccessGrantRoleFacet{RoleID: ident.NewIdent(accessRoleIdent, id.String()), Name: name, Count: count}
	}
	facets.roles = make([]*AccessGrantRoleFacet, 0, len(roleCounts))
	for id, count := range roleCounts {
		facets.roles = append(facets.roles, option(id, count))
	}
	compare := func(a, b *AccessGrantRoleFacet) int {
		if order := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); order != 0 {
			return order
		}
		return strings.Compare(a.RoleID.ID, b.RoleID.ID)
	}
	slices.SortFunc(facets.roles, compare)
	for id := range c.filter.roleIDs {
		facets.selectedRoles = append(facets.selectedRoles, option(id, roleCounts[id]))
	}
	slices.SortFunc(facets.selectedRoles, compare)
	if id := c.filter.legacyRoleID; id != nil {
		facets.SelectedRole = option(*id, roleCounts[*id])
	}
	return facets, nil
}

func countAccessGrantSubjectFacets(subjects []*AccessGrantSubject, filter accessGrantSubjectFilter) (map[AccessGrantSubjectType]int, map[bool]int, map[uuid.UUID]int) {
	types := make(map[AccessGrantSubjectType]int)
	sources := make(map[bool]int)
	roles := make(map[uuid.UUID]int)
	for _, subject := range subjects {
		kind := subject.subjectType()
		matchesType := filter.matchesType(kind)
		countType := false
		matchingSources := make(map[bool]bool)
		matchingRoles := make(map[uuid.UUID]bool)
		for _, binding := range subject.bindings {
			// Keep every granted role searchable, even if its count with other filters is zero.
			if _, exists := roles[binding.RoleID]; !exists {
				roles[binding.RoleID] = 0
			}
			if filter.excluded[subject.id] || !filter.matchesTerms(binding) {
				continue
			}
			matchesRole, matchesSource := filter.matchesRole(binding), filter.matchesSource(binding)
			countType = countType || (matchesRole && matchesSource)
			if matchesType && matchesRole {
				matchingSources[!binding.editable()] = true
			}
			if matchesType && matchesSource {
				matchingRoles[binding.RoleID] = true
			}
		}
		if countType {
			types[kind]++
		}
		for source := range matchingSources {
			sources[source]++
		}
		for role := range matchingRoles {
			roles[role]++
		}
	}
	return types, sources, roles
}
