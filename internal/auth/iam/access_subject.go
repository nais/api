package iam

import (
	"context"
	"errors"
	"strings"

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

func ListAccessGrantSubjects(ctx context.Context, actor Principal, team slug.Slug, input *AccessGrantSubjectFilter, page *pagination.Pagination) (*AccessGrantSubjectConnection, error) {
	bindings, err := ListBindings(ctx, actor, ScopeTeam, &team, false)
	if err != nil {
		return nil, err
	}
	subjects := groupAccessGrantSubjects(team, bindings)
	filter, err := prepareAccessGrantSubjectFilter(ctx, team, subjects, input)
	if err != nil {
		return nil, err
	}
	return accessGrantSubjectConnection(team, subjects, filter, page), nil
}

func GetAccessGrantSubject(ctx context.Context, id ident.Ident) (*AccessGrantSubject, error) {
	teamName, _, ok := strings.Cut(id.ID, "|")
	team := slug.Slug(teamName)
	if !ok || team.Validate() != nil {
		return nil, apierror.ErrNotFound
	}
	actor, err := PrincipalFromContext(ctx)
	if err != nil {
		return nil, err
	}
	bindings, err := ListBindings(ctx, actor, ScopeTeam, &team, false)
	if errors.Is(err, ErrPermissionDenied) {
		return nil, apierror.ErrNotFound
	} else if err != nil {
		return nil, err
	}

	subject := &AccessGrantSubject{id: id}
	for _, binding := range bindings {
		if accessGrantSubjectID(team, binding) == id {
			subject.bindings = append(subject.bindings, binding)
		}
	}
	if len(subject.bindings) == 0 {
		return nil, apierror.ErrNotFound
	}
	return subject, nil
}

func groupAccessGrantSubjects(team slug.Slug, bindings []*Binding) []*AccessGrantSubject {
	subjects := make([]*AccessGrantSubject, 0)
	byID := make(map[ident.Ident]*AccessGrantSubject)
	for _, binding := range bindings {
		id := accessGrantSubjectID(team, binding)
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

func accessGrantSubjectID(team slug.Slug, b *Binding) ident.Ident {
	kind := string(b.PrincipalKind)
	switch {
	case b.UserID != nil:
		return ident.NewIdent(accessGrantSubjectIdent, team.String(), kind, b.UserID.String())
	case b.ServiceAccountID != nil:
		return ident.NewIdent(accessGrantSubjectIdent, team.String(), kind, b.ServiceAccountID.String())
	case b.GitHubRepositoryID != nil:
		return ident.NewIdent(accessGrantSubjectIdent, team.String(), kind, "id", *b.GitHubRepositoryID)
	case b.GitHubRepositoryName != nil:
		return ident.NewIdent(accessGrantSubjectIdent, team.String(), kind, "name", strings.ToLower(*b.GitHubRepositoryName))
	default:
		return ident.NewIdent(accessGrantSubjectIdent, team.String(), kind)
	}
}
