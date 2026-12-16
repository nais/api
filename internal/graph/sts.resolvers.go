package graph

import (
	"context"

	"github.com/nais/api/internal/auth/authz"
	env "github.com/nais/api/internal/environment"
	"github.com/nais/api/internal/feature/sts"
	"github.com/nais/api/internal/graph/gengql"
	"github.com/nais/api/internal/graph/model"
)

func (r *adminResolver) StsConfiguration(ctx context.Context, obj *model.Admin, environment string) (*sts.StsConfiguration, error) {
	if _, err := env.Get(ctx, environment); err != nil {
		return nil, err
	}
	return sts.Get(ctx, environment)
}

func (r *mutationResolver) UpdateStsConfiguration(ctx context.Context, input sts.UpdateStsConfigurationInput) (*sts.UpdateStsConfigurationPayload, error) {
	if err := authz.RequireGlobalAdmin(ctx); err != nil {
		return nil, err
	}
	if _, err := env.Get(ctx, input.Environment); err != nil {
		return nil, err
	}

	configuration, err := sts.Update(ctx, input)
	if err != nil {
		return nil, err
	}
	return &sts.UpdateStsConfigurationPayload{Configuration: configuration}, nil
}

func (r *queryResolver) Admin(ctx context.Context) (*model.Admin, error) {
	if err := authz.RequireGlobalAdmin(ctx); err != nil {
		return nil, err
	}
	return &model.Admin{}, nil
}

func (r *Resolver) Admin() gengql.AdminResolver { return &adminResolver{r} }

type adminResolver struct{ *Resolver }
