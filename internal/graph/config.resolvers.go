package graph

import (
	"context"
	"errors"
	"slices"

	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/environmentmapper"
	"github.com/nais/api/internal/graph/gengql"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/kubernetes/watcher"
	"github.com/nais/api/internal/team"
	"github.com/nais/api/internal/user"
	"github.com/nais/api/internal/v0s"
	"github.com/nais/api/internal/workload"
	"github.com/nais/api/internal/workload/application"
	"github.com/nais/api/internal/workload/config"
	"github.com/nais/api/internal/workload/job"
)

func (r *applicationResolver) Configs(ctx context.Context, obj *application.Application, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*pagination.FacetableConnection[*config.Config, *config.ConfigFilter], error) {
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}

	return config.ListForWorkload(ctx, obj.TeamSlug, obj.EnvironmentName, obj, page)
}

func (r *configResolver) TeamEnvironment(ctx context.Context, obj *config.Config) (*team.TeamEnvironment, error) {
	return team.GetTeamEnvironment(ctx, obj.TeamSlug, obj.EnvironmentName)
}

func (r *configResolver) Team(ctx context.Context, obj *config.Config) (*team.Team, error) {
	return team.Get(ctx, obj.TeamSlug)
}

func (r *configResolver) Values(ctx context.Context, obj *config.Config) ([]*config.ConfigValue, error) {
	return config.ValuesFromConfig(obj), nil
}

func (r *configResolver) Applications(ctx context.Context, obj *config.Config, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*pagination.FacetableConnection[*application.Application, *application.TeamApplicationsFilter], error) {
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}

	allApps := application.ListAllForTeamInEnvironment(ctx, obj.TeamSlug, obj.EnvironmentName)

	ret := make([]*application.Application, 0)
	for _, app := range allApps {
		if slices.Contains(app.GetConfigs(), obj.Name) {
			ret = append(ret, app)
		}
	}

	apps := pagination.Slice(ret, page)
	conn := pagination.NewConnection(apps, page, len(ret))
	return pagination.NewFacetableConnection(conn, ret, (*application.TeamApplicationsFilter)(nil)), nil
}

func (r *configResolver) Jobs(ctx context.Context, obj *config.Config, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*pagination.FacetableConnection[*job.Job, *job.TeamJobsFilter], error) {
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}

	allJobs := job.ListAllForTeamInEnvironment(ctx, obj.TeamSlug, obj.EnvironmentName)

	ret := make([]*job.Job, 0)
	for _, j := range allJobs {
		if slices.Contains(j.GetConfigs(), obj.Name) {
			ret = append(ret, j)
		}
	}

	jobs := pagination.Slice(ret, page)
	conn := pagination.NewConnection(jobs, page, len(ret))
	return pagination.NewFacetableConnection(conn, ret, (*job.TeamJobsFilter)(nil)), nil
}

func (r *configResolver) Workloads(ctx context.Context, obj *config.Config, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*workload.WorkloadConnection, error) {
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}

	ret := make([]workload.Workload, 0)

	applications := application.ListAllForTeamInEnvironment(ctx, obj.TeamSlug, obj.EnvironmentName)
	for _, app := range applications {
		if slices.Contains(app.GetConfigs(), obj.Name) {
			ret = append(ret, app)
		}
	}

	jobs := job.ListAllForTeamInEnvironment(ctx, obj.TeamSlug, obj.EnvironmentName)
	for _, j := range jobs {
		if slices.Contains(j.GetConfigs(), obj.Name) {
			ret = append(ret, j)
		}
	}

	slices.SortStableFunc(ret, func(a, b workload.Workload) int {
		return model.Compare(a.GetName(), b.GetName(), model.OrderDirectionAsc)
	})
	workloads := pagination.Slice(ret, page)
	return newWorkloadConnection(v0s.Scope{Team: obj.TeamSlug, Environment: obj.EnvironmentName}, ret, workloads, page, nil), nil
}

func (r *configResolver) LastModifiedBy(ctx context.Context, obj *config.Config) (*user.User, error) {
	if obj.ModifiedByUserEmail == nil {
		return nil, nil
	}

	u, err := user.GetByEmail(ctx, *obj.ModifiedByUserEmail)
	if err != nil {
		if _, ok := errors.AsType[user.ErrNotFound](err); ok {
			return nil, nil
		}
		return nil, err
	}
	return u, nil
}

func (r *configResolver) ActivityLog(ctx context.Context, obj *config.Config, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor, filter *activitylog.ActivityLogFilter) (*activitylog.ActivityLogEntryConnection, error) {
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}

	return activitylog.ListForResourceTeamAndEnvironment(
		ctx,
		"CONFIG",
		obj.TeamSlug,
		obj.Name,
		environmentmapper.EnvironmentName(obj.EnvironmentName),
		page,
		filter,
	)
}

func (r *configConnectionResolver) Facets(ctx context.Context, obj *pagination.FacetableConnection[*config.Config, *config.ConfigFilter]) (*config.ConfigFacets, error) {
	return &config.ConfigFacets{
		AllConfigs: obj.GetAllItems(),
		Filter:     obj.GetFilter(),
	}, nil
}

func (r *jobResolver) Configs(ctx context.Context, obj *job.Job, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*pagination.FacetableConnection[*config.Config, *config.ConfigFilter], error) {
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}

	return config.ListForWorkload(ctx, obj.TeamSlug, obj.EnvironmentName, obj, page)
}

func (r *mutationResolver) CreateConfig(ctx context.Context, input config.CreateConfigInput) (*config.CreateConfigPayload, error) {
	req, err := iam.CreateResourceCheck(config.PermissionCreate, input.TeamSlug, input.EnvironmentName, config.TargetKindConfig, input.Name, input.Labels)
	if err != nil {
		return nil, err
	}
	ctx, err = iam.CheckOrLegacy(ctx, req, func(ctx context.Context) error {
		return authz.CanCreateConfigs(ctx, input.TeamSlug)
	})
	if err != nil {
		return nil, err
	}

	c, err := config.Create(ctx, input)
	if err != nil {
		return nil, err
	}

	return &config.CreateConfigPayload{
		Config: c,
	}, nil
}

func (r *mutationResolver) UpdateConfig(ctx context.Context, input config.UpdateConfigInput) (*config.UpdateConfigPayload, error) {
	var desiredLabels *[]*model.ResourceLabel
	if input.Labels != nil {
		desiredLabels = &input.Labels
	}
	ctx, err := iam.CheckExistingResourceOrLegacy(
		ctx,
		config.PermissionUpdate,
		input.TeamSlug,
		input.EnvironmentName,
		config.TargetKindConfig,
		input.Name,
		desiredLabels,
		func() (map[string]string, string, bool, error) {
			cfg, err := config.Get(ctx, input.TeamSlug, input.EnvironmentName, input.Name)
			if err != nil {
				if errors.Is(err, &watcher.ErrorNotFound{}) {
					return nil, "", false, nil
				}
				return nil, "", false, err
			}
			return iam.LabelsMap(cfg.Labels), "", true, nil
		},
		func(ctx context.Context) error { return authz.CanUpdateConfigs(ctx, input.TeamSlug) },
	)
	if err != nil {
		return nil, err
	}

	c, err := config.Update(ctx, input)
	if err != nil {
		return nil, err
	}

	return &config.UpdateConfigPayload{
		Config: c,
	}, nil
}

func (r *mutationResolver) AddConfigValue(ctx context.Context, input config.AddConfigValueInput) (*config.AddConfigValuePayload, error) {
	ctx, err := iam.CheckExistingResourceOrLegacy(
		ctx,
		config.PermissionUpdate,
		input.TeamSlug,
		input.EnvironmentName,
		config.TargetKindConfig,
		input.Name,
		nil,
		func() (map[string]string, string, bool, error) {
			cfg, err := config.Get(ctx, input.TeamSlug, input.EnvironmentName, input.Name)
			if err != nil {
				if errors.Is(err, &watcher.ErrorNotFound{}) {
					return nil, "", false, nil
				}
				return nil, "", false, err
			}
			return iam.LabelsMap(cfg.Labels), "", true, nil
		},
		func(ctx context.Context) error { return authz.CanUpdateConfigs(ctx, input.TeamSlug) },
	)
	if err != nil {
		return nil, err
	}

	c, err := config.AddConfigValue(ctx, input.TeamSlug, input.EnvironmentName, input.Name, input.Value)
	if err != nil {
		return nil, err
	}

	return &config.AddConfigValuePayload{
		Config: c,
	}, nil
}

func (r *mutationResolver) UpdateConfigValue(ctx context.Context, input config.UpdateConfigValueInput) (*config.UpdateConfigValuePayload, error) {
	ctx, err := iam.CheckExistingResourceOrLegacy(
		ctx,
		config.PermissionUpdate,
		input.TeamSlug,
		input.EnvironmentName,
		config.TargetKindConfig,
		input.Name,
		nil,
		func() (map[string]string, string, bool, error) {
			cfg, err := config.Get(ctx, input.TeamSlug, input.EnvironmentName, input.Name)
			if err != nil {
				if errors.Is(err, &watcher.ErrorNotFound{}) {
					return nil, "", false, nil
				}
				return nil, "", false, err
			}
			return iam.LabelsMap(cfg.Labels), "", true, nil
		},
		func(ctx context.Context) error { return authz.CanUpdateConfigs(ctx, input.TeamSlug) },
	)
	if err != nil {
		return nil, err
	}

	c, err := config.UpdateConfigValue(ctx, input.TeamSlug, input.EnvironmentName, input.Name, input.Value)
	if err != nil {
		return nil, err
	}

	return &config.UpdateConfigValuePayload{
		Config: c,
	}, nil
}

func (r *mutationResolver) RemoveConfigValue(ctx context.Context, input config.RemoveConfigValueInput) (*config.RemoveConfigValuePayload, error) {
	ctx, err := iam.CheckExistingResourceOrLegacy(
		ctx,
		config.PermissionUpdate,
		input.TeamSlug,
		input.EnvironmentName,
		config.TargetKindConfig,
		input.ConfigName,
		nil,
		func() (map[string]string, string, bool, error) {
			cfg, err := config.Get(ctx, input.TeamSlug, input.EnvironmentName, input.ConfigName)
			if err != nil {
				if errors.Is(err, &watcher.ErrorNotFound{}) {
					return nil, "", false, nil
				}
				return nil, "", false, err
			}
			return iam.LabelsMap(cfg.Labels), "", true, nil
		},
		func(ctx context.Context) error { return authz.CanUpdateConfigs(ctx, input.TeamSlug) },
	)
	if err != nil {
		return nil, err
	}

	c, err := config.RemoveConfigValue(ctx, input.TeamSlug, input.EnvironmentName, input.ConfigName, input.ValueName)
	if err != nil {
		return nil, err
	}

	return &config.RemoveConfigValuePayload{
		Config: c,
	}, nil
}

func (r *mutationResolver) DeleteConfig(ctx context.Context, input config.DeleteConfigInput) (*config.DeleteConfigPayload, error) {
	ctx, err := iam.CheckExistingResourceOrLegacy(
		ctx,
		config.PermissionDelete,
		input.TeamSlug,
		input.EnvironmentName,
		config.TargetKindConfig,
		input.Name,
		nil,
		func() (map[string]string, string, bool, error) {
			cfg, err := config.Get(ctx, input.TeamSlug, input.EnvironmentName, input.Name)
			if err != nil {
				if errors.Is(err, &watcher.ErrorNotFound{}) {
					return nil, "", false, nil
				}
				return nil, "", false, err
			}
			return iam.LabelsMap(cfg.Labels), "", true, nil
		},
		func(ctx context.Context) error { return authz.CanDeleteConfigs(ctx, input.TeamSlug) },
	)
	if err != nil {
		return nil, err
	}

	if err := config.Delete(ctx, input.TeamSlug, input.EnvironmentName, input.Name); err != nil {
		return nil, err
	}

	return &config.DeleteConfigPayload{
		ConfigDeleted: true,
	}, nil
}

// Configs returns all configs for a team.
func (r *teamResolver) Configs(ctx context.Context, obj *team.Team, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor, orderBy *config.ConfigOrder, filter *config.ConfigFilter) (*pagination.FacetableConnection[*config.Config, *config.ConfigFilter], error) {
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}

	return config.ListForTeam(ctx, obj.Slug, page, orderBy, filter)
}

// Config returns a single config by name.
func (r *teamEnvironmentResolver) Config(ctx context.Context, obj *team.TeamEnvironment, name string) (*config.Config, error) {
	return config.Get(ctx, obj.TeamSlug, obj.EnvironmentName, name)
}

func (r *teamInventoryCountsResolver) Configs(ctx context.Context, obj *team.TeamInventoryCounts) (*config.TeamInventoryCountConfigs, error) {
	return &config.TeamInventoryCountConfigs{
		Total: config.CountForTeam(ctx, obj.TeamSlug),
	}, nil
}

func (r *Resolver) Config() gengql.ConfigResolver { return &configResolver{r} }

func (r *Resolver) ConfigConnection() gengql.ConfigConnectionResolver {
	return &configConnectionResolver{r}
}

type (
	configResolver           struct{ *Resolver }
	configConnectionResolver struct{ *Resolver }
)
