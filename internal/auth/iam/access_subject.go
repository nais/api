package iam

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nais/api/internal/auth/iam/iamsql"
	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/slug"
)

type AccessGrantSubjectEdge = pagination.Edge[*AccessGrantSubject]

type AccessGrantSubject struct {
	id       ident.Ident
	bindings []*Binding
}

func (*AccessGrantSubject) IsNode() {}

func (s *AccessGrantSubject) ID() ident.Ident { return s.id }

func (s *AccessGrantSubject) RepresentativeGrant() *AccessGrant {
	return &AccessGrant{Binding: s.bindings[0]}
}

func (s *AccessGrantSubject) Audience() *AccessGrantAudience {
	return s.RepresentativeGrant().Audience()
}

func (s *AccessGrantSubject) RepositoryName() *string {
	return s.RepresentativeGrant().RepositoryName()
}

func (s *AccessGrantSubject) Grants(first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*AccessGrantConnection, error) {
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}
	return accessGrantConnection(s.bindings, page, nil), nil
}

func ListAccessGrantSubjects(ctx context.Context, actor Principal, team *slug.Slug, input *AccessGrantSubjectFilter, page *pagination.Pagination) (*AccessGrantSubjectConnection, error) {
	bindings, err := ListBindings(ctx, actor, AccessScope(nil, team), team, false)
	if err != nil {
		return nil, err
	}
	scopeKey := string(ScopeTenant)
	if team != nil {
		scopeKey = team.String()
	}
	subjects := groupAccessGrantSubjects(scopeKey, bindings)
	filter, err := prepareAccessGrantSubjectFilter(input)
	if err != nil {
		return nil, err
	}
	var search string
	if filter.Search != nil {
		search = strings.TrimSpace(*filter.Search)
	}
	filter.excluded, err = prepareAccessGrantSubjectRecipients(ctx, scopeKey, subjects, search)
	if err != nil {
		return nil, err
	}
	return accessGrantSubjectConnection(team, subjects, filter, page), nil
}

func prepareAccessGrantSubjectRecipients(ctx context.Context, scopeKey string, subjects []*AccessGrantSubject, search string) (map[ident.Ident]bool, error) {
	params := iamsql.ListAccessGrantRecipientLabelsParams{Search: search}
	for _, subject := range subjects {
		binding := subject.bindings[0]
		if binding.UserID != nil {
			params.UserIds = append(params.UserIds, *binding.UserID)
		} else if binding.ServiceAccountID != nil {
			params.ServiceAccountIds = append(params.ServiceAccountIds, *binding.ServiceAccountID)
		}
	}
	labels := make(map[ident.Ident]*iamsql.ListAccessGrantRecipientLabelsRow)
	if len(params.UserIds)+len(params.ServiceAccountIds) > 0 {
		q, err := db(ctx)
		if err != nil {
			return nil, err
		}
		rows, err := q.ListAccessGrantRecipientLabels(ctx, params)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			labels[ident.NewIdent(accessGrantSubjectIdent, scopeKey, row.PrincipalKind, row.ID.String())] = row
		}
	}

	type sortKey struct {
		priority int
		label    string
	}
	keys := make(map[ident.Ident]sortKey, len(subjects))
	excluded := make(map[ident.Ident]bool)
	for _, subject := range subjects {
		key := sortKey{priority: 2}
		var matches bool
		switch row, audience, repository := labels[subject.id], subject.Audience(), subject.RepositoryName(); {
		case row != nil:
			key.label, matches = row.Label, row.MatchesSearch
		case audience != nil:
			switch *audience {
			case AudienceTenantUsers, AudienceTeamOwners:
				key.priority = 0
			case AudienceTeamMembers:
				key.priority = 1
			}
			key.label = audience.label()
			matches = containsFold(key.label, search)
		case repository != nil:
			key.label = *repository
			matches = containsFold(key.label, search)
		}
		if search != "" && !matches {
			excluded[subject.id] = true
		}
		if key.label == "" {
			key.label = "Recipient unavailable"
		}
		key.label = strings.ToLower(key.label)
		keys[subject.id] = key
	}
	slices.SortFunc(subjects, func(a, b *AccessGrantSubject) int {
		ka, kb := keys[a.id], keys[b.id]
		return cmp.Or(cmp.Compare(ka.priority, kb.priority), strings.Compare(ka.label, kb.label), strings.Compare(a.id.ID, b.id.ID))
	})
	return excluded, nil
}

func GetAccessGrantSubject(ctx context.Context, id ident.Ident) (*AccessGrantSubject, error) {
	scopeKey, _, ok := strings.Cut(id.ID, "|")
	if !ok {
		return nil, apierror.ErrNotFound
	}
	var team *slug.Slug
	if scopeKey != string(ScopeTenant) {
		teamSlug := slug.Slug(scopeKey)
		if teamSlug.Validate() != nil {
			return nil, apierror.ErrNotFound
		}
		team = &teamSlug
	}
	actor, err := PrincipalFromContext(ctx)
	if err != nil {
		return nil, err
	}
	bindings, err := ListBindings(ctx, actor, AccessScope(nil, team), team, false)
	if errors.Is(err, ErrPermissionDenied) {
		return nil, apierror.ErrNotFound
	} else if err != nil {
		return nil, err
	}

	subject := &AccessGrantSubject{id: id}
	for _, binding := range bindings {
		if accessGrantSubjectID(scopeKey, binding) == id {
			subject.bindings = append(subject.bindings, binding)
		}
	}
	if len(subject.bindings) == 0 {
		return nil, apierror.ErrNotFound
	}
	return subject, nil
}

func groupAccessGrantSubjects(scopeKey string, bindings []*Binding) []*AccessGrantSubject {
	subjects := make([]*AccessGrantSubject, 0)
	byID := make(map[ident.Ident]*AccessGrantSubject)
	for _, binding := range bindings {
		id := accessGrantSubjectID(scopeKey, binding)
		subject := byID[id]
		if subject == nil {
			subject = &AccessGrantSubject{id: id}
			byID[id] = subject
			subjects = append(subjects, subject)
		}
		subject.bindings = append(subject.bindings, binding)
	}
	return subjects
}

func accessGrantSubjectID(scopeKey string, b *Binding) ident.Ident {
	kind := string(b.PrincipalKind)
	switch {
	case b.UserID != nil:
		return ident.NewIdent(accessGrantSubjectIdent, scopeKey, kind, b.UserID.String())
	case b.ServiceAccountID != nil:
		return ident.NewIdent(accessGrantSubjectIdent, scopeKey, kind, b.ServiceAccountID.String())
	case b.GitHubRepositoryID != nil:
		return ident.NewIdent(accessGrantSubjectIdent, scopeKey, kind, "id", *b.GitHubRepositoryID)
	case b.GitHubRepositoryName != nil:
		return ident.NewIdent(accessGrantSubjectIdent, scopeKey, kind, "name", strings.ToLower(*b.GitHubRepositoryName))
	default:
		return ident.NewIdent(accessGrantSubjectIdent, scopeKey, kind)
	}
}
