package iam

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/auth/middleware/github"
)

type Principal struct {
	Kind           PrincipalKind
	UserID         uuid.UUID
	ServiceAccount uuid.UUID
	RepositoryName string
	RepositoryID   string
	Identity       string
}

func (p Principal) Valid() bool {
	switch p.Kind {
	case PrincipalUser:
		return p.UserID != uuid.Nil && p.Identity != ""
	case PrincipalServiceAccount:
		return p.ServiceAccount != uuid.Nil && p.Identity != ""
	case PrincipalGitHubRepository:
		return p.RepositoryName != "" && p.Identity != ""
	case PrincipalSystem:
		return p.Identity != ""
	default:
		return false
	}
}

func UserPrincipal(id uuid.UUID, email string) Principal {
	return Principal{
		Kind:     PrincipalUser,
		UserID:   id,
		Identity: email,
	}
}

func ServiceAccountPrincipal(id uuid.UUID, name string) Principal {
	return Principal{
		Kind:           PrincipalServiceAccount,
		ServiceAccount: id,
		Identity:       name,
	}
}

func GitHubRepositoryPrincipal(repoName, repoID string) Principal {
	return Principal{
		Kind:           PrincipalGitHubRepository,
		RepositoryName: repoName,
		RepositoryID:   repoID,
		Identity:       fmt.Sprintf("github-repo:%s", repoName),
	}
}

func SystemPrincipal(component string) Principal {
	if component == "" {
		component = "system"
	}
	return Principal{
		Kind:     PrincipalSystem,
		Identity: component,
	}
}

type githubOIDCUser interface {
	IsGitHubActions()
	GitHubActorClaims() *github.GitHubActorClaims
}

func PrincipalFromAuthenticatedUser(u authz.AuthenticatedUser) (Principal, error) {
	if u == nil {
		return Principal{}, fmt.Errorf("unauthenticated caller")
	}

	if gh, ok := u.(githubOIDCUser); ok {
		claims := gh.GitHubActorClaims()
		if claims == nil || claims.Repository == "" {
			return Principal{}, fmt.Errorf("github repository principal missing repository claim")
		}
		return GitHubRepositoryPrincipal(claims.Repository, claims.RepositoryID), nil
	}

	if u.IsServiceAccount() {
		id := u.GetID()
		if id == uuid.Nil {
			return Principal{}, fmt.Errorf("service account principal missing UUID")
		}
		return ServiceAccountPrincipal(id, u.Identity()), nil
	}

	id := u.GetID()
	if id == uuid.Nil {
		return Principal{}, fmt.Errorf("user principal missing UUID")
	}
	return UserPrincipal(id, u.Identity()), nil
}

func PrincipalFromContext(ctx context.Context) (Principal, error) {
	actor := authz.ActorFromContext(ctx)
	if actor == nil || actor.User == nil {
		return Principal{}, fmt.Errorf("no actor in context")
	}
	return PrincipalFromAuthenticatedUser(actor.User)
}
