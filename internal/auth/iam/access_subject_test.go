package iam

import (
	"testing"

	"github.com/google/uuid"
	"github.com/nais/api/internal/graph/pagination"
)

func TestAccessGrantSubjectsPaginateAfterGrouping(t *testing.T) {
	recipient := uuid.New()
	firstGrant := &Binding{ID: uuid.New(), PrincipalKind: PrincipalUser, UserID: &recipient, RoleID: uuid.New()}
	secondGrant := &Binding{ID: uuid.New(), PrincipalKind: PrincipalUser, UserID: &recipient, RoleID: uuid.New()}
	serviceGrant := &Binding{ID: uuid.New(), PrincipalKind: PrincipalServiceAccount, ServiceAccountID: &recipient}
	bindings := []*Binding{firstGrant, serviceGrant, secondGrant}

	firstPage, err := pagination.ParsePage(new(1), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	first := accessGrantSubjectConnection("payments", bindings, firstPage)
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
	next := accessGrantSubjectConnection("payments", bindings, nextPage)
	if next.PageInfo.HasNextPage || len(next.Edges) != 1 ||
		next.Nodes()[0].ID() == subject.ID() || next.Nodes()[0].bindings[0] != serviceGrant {
		t.Fatalf("expected a separate service account recipient, got %+v", next)
	}

	previousPage, err := pagination.ParsePage(nil, nil, new(1), next.PageInfo.StartCursor)
	if err != nil {
		t.Fatal(err)
	}
	previous := accessGrantSubjectConnection("payments", bindings, previousPage)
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
	conn := accessGrantSubjectConnection("payments", bindings, nil)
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
