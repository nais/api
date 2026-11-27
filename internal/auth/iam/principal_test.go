package iam_test

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/auth/middleware"
	"github.com/nais/api/internal/auth/middleware/github"
	"github.com/nais/api/internal/serviceaccount"
	"github.com/nais/api/internal/user"
)

func TestPrincipalFromAuthenticatedUser(t *testing.T) {
	userID := uuid.New()
	saID := uuid.New()

	tests := []struct {
		name    string
		actor   any
		want    iam.Principal
		wantErr bool
	}{
		{
			name: "human user",
			actor: &user.User{
				UUID:  userID,
				Email: "dev@example.com",
			},
			want: iam.Principal{
				Kind:     iam.PrincipalUser,
				UserID:   userID,
				Identity: "dev@example.com",
			},
		},
		{
			name: "service account",
			actor: &serviceaccount.ServiceAccount{
				UUID: saID,
				Name: "ci-bot",
			},
			want: iam.Principal{
				Kind:           iam.PrincipalServiceAccount,
				ServiceAccount: saID,
				Identity:       "ci-bot",
			},
		},
		{
			name: "github repository remains distinct from service account despite IsServiceAccount true",
			actor: &middleware.GitHubRepoActor{
				RepositoryName: "nais/example",
				Claims: github.GitHubActorClaims{
					Repository:   "nais/example",
					RepositoryID: "424242",
				},
			},
			want: iam.Principal{
				Kind:           iam.PrincipalGitHubRepository,
				RepositoryName: "nais/example",
				RepositoryID:   "424242",
				Identity:       "github-repo:nais/example",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u, _ := tt.actor.(interface {
				GetID() uuid.UUID
				Identity() string
				IsServiceAccount() bool
				IsAdmin() bool
				GCPTeamGroups(context.Context) ([]string, error)
			})
			got, err := iam.PrincipalFromAuthenticatedUser(u)
			if (err != nil) != tt.wantErr {
				t.Fatalf("PrincipalFromAuthenticatedUser() error = %v, wantErr %v", err, tt.wantErr)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("PrincipalFromAuthenticatedUser() mismatch (-want +got):\n%s", diff)
			}
			if !got.Valid() {
				t.Errorf("Principal.Valid() = false for %+v", got)
			}
		})
	}
}
