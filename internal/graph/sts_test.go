package graph

import (
	"errors"
	"testing"

	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/feature/sts"
	"github.com/nais/api/internal/user"
)

func TestStsConfigurationRequiresTenantAdmin(t *testing.T) {
	r := &Resolver{}
	ctx := authz.ContextWithActor(t.Context(), &user.User{}, nil)
	if _, err := r.Query().Admin(ctx); !errors.Is(err, authz.ErrUnauthorized) {
		t.Errorf("non-admin read: got %v, want unauthorized", err)
	}
	if _, err := r.Mutation().UpdateStsConfiguration(ctx, sts.UpdateStsConfigurationInput{}); !errors.Is(err, authz.ErrUnauthorized) {
		t.Errorf("non-admin write: got %v, want unauthorized", err)
	}

	admin := authz.ContextWithActor(t.Context(), &user.User{Admin: true}, nil)
	if _, err := r.Query().Admin(admin); err != nil {
		t.Errorf("tenant admin could not access admin settings: %v", err)
	}
}
