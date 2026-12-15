package authz

import (
	"context"

	"github.com/google/uuid"
)

type ContextKey string

type AuthenticatedUser interface {
	GetID() uuid.UUID
	Identity() string
	IsServiceAccount() bool
	IsAdmin() bool
	GCPTeamGroups(ctx context.Context) ([]string, error)
}

type AuthMethod string

const (
	AuthSessionCookie  AuthMethod = "session_cookie"
	AuthZitadelJWT     AuthMethod = "zitadel_jwt"
	AuthServiceAccount AuthMethod = "service_account"
	AuthGitHubOIDC     AuthMethod = "github_oidc"
	AuthDevHeader      AuthMethod = "dev_header"
	AuthUnknown        AuthMethod = "unknown"
)

type Actor struct {
	User       AuthenticatedUser
	Roles      []*Role
	AuthMethod AuthMethod
}

const contextKeyUser ContextKey = "actor"

// ContextWithActor Return a context with an actor attached to it.
func ContextWithActor(ctx context.Context, user AuthenticatedUser, roles []*Role) context.Context {
	return ContextWithAuthenticatedActor(ctx, user, roles, AuthUnknown)
}

func ContextWithAuthenticatedActor(ctx context.Context, user AuthenticatedUser, roles []*Role, method AuthMethod) context.Context {
	return context.WithValue(ctx, contextKeyUser, &Actor{
		User:       user,
		Roles:      roles,
		AuthMethod: method,
	})
}

// ActorFromContext Get the actor stored in the context. Requires that a middleware has stored an actor in the first
// place.
func ActorFromContext(ctx context.Context) *Actor {
	actor, _ := ctx.Value(contextKeyUser).(*Actor)
	return actor
}
