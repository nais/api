package graph

import (
	"context"

	"github.com/nais/api/internal/auth/authz"
	env "github.com/nais/api/internal/environment"
	"github.com/nais/api/internal/feature"
	"github.com/nais/api/internal/feature/sts"
	"github.com/nais/api/internal/graph/apierror"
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

	configuration, updatedFields, err := sts.Update(ctx, input)
	if err != nil {
		return nil, err
	}
	if len(updatedFields) > 0 {
		logErr := feature.RecordSettingsUpdate(ctx, authz.ActorFromContext(ctx).User, "STS", input.Environment, updatedFields...)
		if logErr != nil {
			r.log.WithError(logErr).WithField("environment", input.Environment).Warn("STS configuration saved but activity log could not be recorded")
		}
		if err := sts.Restart(ctx, input.Environment); err != nil {
			r.log.WithError(err).WithField("environment", input.Environment).Warn("STS configuration saved but rollout could not be started")
			return nil, apierror.Errorf("Issuer settings were saved, but the STS rollout could not be started. Reload to see the saved settings and contact the Nais team to apply them.")
		}
		if logErr != nil {
			return nil, apierror.Errorf("Issuer settings were saved and the rollout was requested, but the activity could not be recorded. Reload to see the saved settings.")
		}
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
