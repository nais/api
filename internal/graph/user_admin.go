package graph

import (
	"context"

	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/user"
)

func (r *mutationResolver) setUserAdmin(ctx context.Context, email string, admin bool) (*user.User, error) {
	if err := authz.RequireGlobalAdmin(ctx); err != nil {
		return nil, err
	}
	if r.userSync == nil {
		return nil, apierror.Errorf("User sync is disabled, so the Google admin group cannot be managed through the API.")
	}
	target, err := user.GetByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if err := r.userSync.SetAdmin(ctx, authz.ActorFromContext(ctx).User.Identity(), target, admin); err != nil {
		return nil, err
	}
	return user.GetByExternalID(ctx, target.ExternalID)
}
