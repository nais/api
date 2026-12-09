package iam

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/slug"
)

func TestAccessGrantSubjectsPaginateAfterGrouping(t *testing.T) {
	recipient := uuid.New()
	firstGrant := &Binding{ID: uuid.New(), PrincipalKind: PrincipalUser, UserID: &recipient, RoleID: uuid.New()}
	secondGrant := &Binding{ID: uuid.New(), PrincipalKind: PrincipalUser, UserID: &recipient, RoleID: uuid.New()}
	serviceGrant := &Binding{ID: uuid.New(), PrincipalKind: PrincipalServiceAccount, ServiceAccountID: &recipient}
	bindings := []*Binding{firstGrant, serviceGrant, secondGrant}
	team := slug.Slug("payments")
	subjects := groupAccessGrantSubjects(team.String(), bindings)

	firstPage, err := pagination.ParsePage(new(1), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	first := accessGrantSubjectConnection(&team, subjects, accessGrantSubjectFilter{}, firstPage)
	if first.PageInfo.TotalCount != 2 || !first.PageInfo.HasNextPage || len(first.Edges) != 1 {
		t.Fatalf("expected one of two recipients, got %+v", first.PageInfo)
	}
	subject := first.Nodes()[0]
	roles, err := subject.Grants(new(1), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if roles.PageInfo.TotalCount != 2 || !roles.PageInfo.HasNextPage || len(roles.Edges) != 1 ||
		roles.Nodes()[0].Binding != firstGrant {
		t.Fatalf("expected first grant for the user, got %+v", roles)
	}
	remaining, err := subject.Grants(new(1), roles.PageInfo.EndCursor, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if remaining.PageInfo.HasNextPage || len(remaining.Edges) != 1 || remaining.Nodes()[0].Binding != secondGrant {
		t.Fatalf("expected the user's other grant, got %+v", remaining)
	}

	nextPage, err := pagination.ParsePage(new(1), first.PageInfo.EndCursor, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	next := accessGrantSubjectConnection(&team, subjects, accessGrantSubjectFilter{}, nextPage)
	if next.PageInfo.HasNextPage || len(next.Edges) != 1 ||
		next.Nodes()[0].ID() == subject.ID() || next.Nodes()[0].bindings[0] != serviceGrant {
		t.Fatalf("expected a separate service account recipient, got %+v", next)
	}

	previousPage, err := pagination.ParsePage(nil, nil, new(1), next.PageInfo.StartCursor)
	if err != nil {
		t.Fatal(err)
	}
	previous := accessGrantSubjectConnection(&team, subjects, accessGrantSubjectFilter{}, previousPage)
	if len(previous.Edges) != 1 || previous.Nodes()[0].ID() != subject.ID() {
		t.Fatalf("backwards pagination should return the first recipient, got %+v", previous)
	}
}

func TestAccessGrantSubjectsUseAudienceAndRepositoryIdentity(t *testing.T) {
	owners := &Binding{PrincipalKind: PrincipalKind(AudienceTeamOwners)}
	members := &Binding{PrincipalKind: PrincipalKind(AudienceTeamMembers)}
	repo := &Binding{PrincipalKind: PrincipalGitHubRepository, GitHubRepositoryID: new("1"), GitHubRepositoryName: new("org/repo")}
	renamed := &Binding{PrincipalKind: PrincipalGitHubRepository, GitHubRepositoryID: new("1"), GitHubRepositoryName: new("org/old-name")}
	reusedName := &Binding{PrincipalKind: PrincipalGitHubRepository, GitHubRepositoryID: new("2"), GitHubRepositoryName: new("org/old-name")}
	bindings := []*Binding{owners, members, repo, renamed, owners, reusedName}
	team := slug.Slug("payments")
	conn := accessGrantSubjectConnection(&team, groupAccessGrantSubjects(team.String(), bindings), accessGrantSubjectFilter{}, nil)
	subjects := conn.Nodes()
	if len(subjects) != 4 || conn.PageInfo.TotalCount != 4 {
		t.Fatalf("expected separate owners, members and two repositories, got %d", conn.PageInfo.TotalCount)
	}
	if len(subjects[0].bindings) != 2 || subjects[0].bindings[0] != owners || subjects[1].bindings[0] != members {
		t.Errorf("expected owners and members to be grouped separately")
	}
	group := subjects[2]
	if len(group.bindings) != 2 || group.bindings[1] != renamed || group.RepositoryName() == nil || *group.RepositoryName() != "org/repo" {
		t.Errorf("expected grants from before and after the repository rename, grouped under the newest name")
	}
	if len(subjects[3].bindings) != 1 || subjects[3].bindings[0] != reusedName {
		t.Errorf("expected a separate group for a different repository using the old name")
	}
}

func TestAccessGrantSubjectFiltersMatchOneGrantAndCountRecipients(t *testing.T) {
	user1, user2, service := uuid.New(), uuid.New(), uuid.New()
	editor, viewer := uuid.New(), uuid.New()
	until := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	condition := new("true")
	bindings := []*Binding{
		{PrincipalKind: PrincipalUser, UserID: &user1, RoleID: editor, Source: BindingSourceManual},
		{PrincipalKind: PrincipalUser, UserID: &user1, RoleID: viewer, Source: BindingSourceManual, ExpiresAt: &until, ConditionCEL: condition},
		{PrincipalKind: PrincipalServiceAccount, ServiceAccountID: &service, RoleID: editor, Source: BindingSourceManual, ExpiresAt: &until, ConditionCEL: condition},
		{PrincipalKind: PrincipalUser, UserID: &user2, RoleID: editor, Source: BindingSourceManual, ExpiresAt: &until, ConditionCEL: condition},
		{PrincipalKind: PrincipalUser, UserID: &user2, RoleID: editor, Source: BindingSourceManual, ExpiresAt: &until, ConditionCEL: condition},
		{PrincipalKind: PrincipalUser, UserID: &user2, RoleID: editor, ExpiresAt: &until, ConditionCEL: condition},
		{PrincipalKind: PrincipalUser, UserID: &user2, RoleID: viewer, Source: BindingSourceManual},
	}
	filter := accessGrantSubjectFilter{
		AccessGrantSubjectFilter: AccessGrantSubjectFilter{
			RecipientType: new(SubjectUser), Managed: new(false), Conditional: new(true), ExpiresBefore: &until,
		},
		roleIDs: map[uuid.UUID]struct{}{editor: {}},
	}
	team := slug.Slug("payments")
	subjects := groupAccessGrantSubjects(team.String(), bindings)
	page, err := pagination.ParsePage(new(1), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	conn := accessGrantSubjectConnection(&team, subjects, filter, page)
	nodes := conn.Nodes()
	if conn.PageInfo.TotalCount != 1 || len(nodes) != 1 || nodes[0].bindings[0].UserID != &user2 {
		t.Fatalf("expected the matching user beyond the first unfiltered page: %v", nodes)
	}
	if len(nodes[0].bindings) != 4 {
		t.Error("matching recipients should retain their other grants")
	}
	types, sources, roles := countAccessGrantSubjectFacets(subjects, filter)
	if diff := cmp.Diff(map[AccessGrantSubjectType]int{SubjectUser: 1, SubjectServiceAccount: 1}, types); diff != "" {
		t.Errorf("recipient type counts (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(map[bool]int{false: 1, true: 1}, sources); diff != "" {
		t.Errorf("grant source counts (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(map[uuid.UUID]int{editor: 1, viewer: 1}, roles); diff != "" {
		t.Errorf("role counts (-want +got):\n%s", diff)
	}

	filter.RecipientTypes = []AccessGrantSubjectType{SubjectUser, SubjectServiceAccount}
	filter.RecipientType = nil
	filter.roleIDs[viewer] = struct{}{}
	multiple := accessGrantSubjectConnection(&team, subjects, filter, page)
	if multiple.PageInfo.TotalCount != 3 || !multiple.PageInfo.HasNextPage ||
		multiple.Nodes()[0].bindings[0].UserID != &user1 {
		t.Errorf("expected either selected role and recipient type to match: %v", multiple.PageInfo)
	}
}
