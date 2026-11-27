package graph

import (
	"context"
	"errors"
	"math"

	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/graph/gengql"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/issue"
	"github.com/nais/api/internal/kubernetes/watcher"
	"github.com/nais/api/internal/team"
	"github.com/nais/api/internal/workload"
	"github.com/nais/api/internal/workload/job"
)

func (r *deleteJobPayloadResolver) Team(ctx context.Context, obj *job.DeleteJobPayload) (*team.Team, error) {
	if obj.TeamSlug == nil {
		return nil, nil
	}
	return team.Get(ctx, *obj.TeamSlug)
}

func (r *deleteJobRunPayloadResolver) Job(ctx context.Context, obj *job.DeleteJobRunPayload) (*job.Job, error) {
	return job.Get(ctx, obj.TeamSlug, obj.EnvironmentName, obj.JobName)
}

func (r *jobResolver) Team(ctx context.Context, obj *job.Job) (*team.Team, error) {
	return team.Get(ctx, obj.TeamSlug)
}

func (r *jobResolver) TeamEnvironment(ctx context.Context, obj *job.Job) (*team.TeamEnvironment, error) {
	return team.GetTeamEnvironment(ctx, obj.TeamSlug, obj.EnvironmentName)
}

func (r *jobResolver) AuthIntegrations(ctx context.Context, obj *job.Job) ([]workload.JobAuthIntegrations, error) {
	ret := make([]workload.JobAuthIntegrations, 0)

	if v := workload.GetEntraIDAuthIntegrationForJob(obj.Spec.Azure); v != nil {
		ret = append(ret, v)
	}

	if v := workload.GetMaskinPortenAuthIntegration(obj.Spec.Maskinporten); v != nil {
		ret = append(ret, v)
	}

	return ret, nil
}

func (r *jobResolver) Runs(ctx context.Context, obj *job.Job, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*pagination.Connection[*job.JobRun], error) {
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}

	return job.Runs(ctx, obj.TeamSlug, obj.EnvironmentName, obj.Name, page)
}

func (r *jobResolver) Manifest(ctx context.Context, obj *job.Job) (*job.JobManifest, error) {
	return job.Manifest(ctx, obj.TeamSlug, obj.EnvironmentName, obj.Name)
}

func (r *jobResolver) ActivityLog(ctx context.Context, obj *job.Job, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor, filter *activitylog.ActivityLogFilter) (*activitylog.ActivityLogEntryConnection, error) {
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}
	return activitylog.ListForResourceTeamAndEnvironment(ctx, "JOB", obj.TeamSlug, obj.Name, obj.EnvironmentName, page, filter)
}

func (r *jobResolver) State(ctx context.Context, obj *job.Job) (job.JobState, error) {
	return job.GetState(ctx, obj)
}

func (r *jobResolver) Issues(ctx context.Context, obj *job.Job, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor, orderBy *issue.IssueOrder, filter *issue.ResourceIssueFilter) (*issue.IssueConnection, error) {
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}

	scope := &issue.IssueScope{
		ResourceName: obj.Name,
		ResourceType: issue.ResourceTypeJob,
		Env:          obj.EnvironmentName,
	}
	var f *issue.IssueFilter
	if filter != nil {
		f = &issue.IssueFilter{ResourceIssueFilter: issue.ResourceIssueFilter{Severity: filter.Severity, IssueType: filter.IssueType}}
	}

	return issue.ListIssues(ctx, obj.TeamSlug, page, orderBy, scope, f)
}

func (r *jobConnectionResolver) Facets(ctx context.Context, obj *pagination.FacetableConnection[*job.Job, *job.TeamJobsFilter]) (*job.JobFacets, error) {
	return &job.JobFacets{
		AllJobs: obj.GetAllItems(),
		Filter:  obj.GetFilter(),
	}, nil
}

func (r *jobRunResolver) Duration(ctx context.Context, obj *job.JobRun) (int, error) {
	return int(math.Round(obj.Duration().Seconds())), nil
}

func (r *jobRunResolver) Instances(ctx context.Context, obj *job.JobRun, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*pagination.Connection[*job.JobRunInstance], error) {
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}

	return job.ListJobRunInstances(ctx, obj.TeamSlug, obj.EnvironmentName, obj.Name, page)
}

func (r *mutationResolver) DeleteJob(ctx context.Context, input job.DeleteJobInput) (*job.DeleteJobPayload, error) {
	ctx, err := iam.CheckExistingResourceOrLegacy(
		ctx,
		job.PermissionDelete,
		input.TeamSlug,
		input.EnvironmentName,
		job.TargetKindJob,
		input.Name,
		nil,
		func() (map[string]string, string, bool, error) {
			j, err := job.Get(ctx, input.TeamSlug, input.EnvironmentName, input.Name)
			if err != nil {
				if errors.Is(err, &watcher.ErrorNotFound{}) {
					return nil, "", false, nil
				}
				return nil, "", false, err
			}
			return iam.LabelsMap(j.Labels), "", true, nil
		},
		func(ctx context.Context) error { return authz.CanDeleteJobs(ctx, input.TeamSlug) },
	)
	if err != nil {
		return nil, err
	}

	return job.Delete(ctx, input.TeamSlug, input.EnvironmentName, input.Name)
}

func (r *mutationResolver) DeleteJobRun(ctx context.Context, input job.DeleteJobRunInput) (*job.DeleteJobRunPayload, error) {
	ctx, err := iam.CheckExistingResourceOrLegacy(
		ctx,
		job.PermissionDelete,
		input.TeamSlug,
		input.EnvironmentName,
		job.TargetKindJob,
		input.RunName,
		nil,
		func() (map[string]string, string, bool, error) {
			jr, err := job.GetJobRun(ctx, input.TeamSlug, input.EnvironmentName, input.RunName)
			if err != nil {
				if errors.Is(err, &watcher.ErrorNotFound{}) {
					return nil, "", false, nil
				}
				return nil, "", false, err
			}
			return jr.RawLabels(), "", true, nil
		},
		func(ctx context.Context) error { return authz.CanDeleteJobs(ctx, input.TeamSlug) },
	)
	if err != nil {
		return nil, err
	}

	return job.DeleteRun(ctx, input.TeamSlug, input.EnvironmentName, input.RunName)
}

func (r *mutationResolver) TriggerJob(ctx context.Context, input job.TriggerJobInput) (*job.TriggerJobPayload, error) {
	ctx, err := iam.CheckExistingResourceOrLegacy(
		ctx,
		job.PermissionTrigger,
		input.TeamSlug,
		input.EnvironmentName,
		job.TargetKindJob,
		input.Name,
		nil,
		func() (map[string]string, string, bool, error) {
			j, err := job.Get(ctx, input.TeamSlug, input.EnvironmentName, input.Name)
			if err != nil {
				if errors.Is(err, &watcher.ErrorNotFound{}) {
					return nil, "", false, nil
				}
				return nil, "", false, err
			}
			return iam.LabelsMap(j.Labels), "", true, nil
		},
		func(ctx context.Context) error { return authz.CanUpdateJobs(ctx, input.TeamSlug) },
	)
	if err != nil {
		return nil, err
	}

	ret, err := job.Trigger(ctx, input.TeamSlug, input.EnvironmentName, input.Name, input.RunName)
	if err != nil {
		return nil, err
	}

	return &job.TriggerJobPayload{
		JobRun:          ret,
		JobName:         input.Name,
		TeamSlug:        input.TeamSlug,
		EnvironmentName: input.EnvironmentName,
	}, nil
}

func (r *mutationResolver) UpdateJob(ctx context.Context, input job.UpdateJobInput) (*job.UpdateJobPayload, error) {
	ctx, err := iam.CheckExistingResourceOrLegacy(
		ctx,
		job.PermissionUpdate,
		input.TeamSlug,
		input.EnvironmentName,
		job.TargetKindJob,
		input.Name,
		nil,
		func() (map[string]string, string, bool, error) {
			j, err := job.Get(ctx, input.TeamSlug, input.EnvironmentName, input.Name)
			if err != nil {
				if errors.Is(err, &watcher.ErrorNotFound{}) {
					return nil, "", false, nil
				}
				return nil, "", false, err
			}
			return iam.LabelsMap(j.Labels), "", true, nil
		},
		func(ctx context.Context) error { return authz.CanUpdateJobs(ctx, input.TeamSlug) },
	)
	if err != nil {
		return nil, err
	}

	return job.Update(ctx, input)
}

func (r *teamResolver) Jobs(ctx context.Context, obj *team.Team, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor, orderBy *job.JobOrder, filter *job.TeamJobsFilter) (*pagination.FacetableConnection[*job.Job, *job.TeamJobsFilter], error) {
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}

	// Fetch all jobs for the team (unfiltered) for facet computation.
	// Pass nil orderBy to avoid expensive sorting (e.g. STATE) on items that may be filtered out.
	unfilteredJobs := job.ListAllForTeam(ctx, obj.Slug, nil, nil)

	if orderBy == nil {
		orderBy = &job.JobOrder{Field: "NAME", Direction: model.OrderDirectionAsc}
	}

	return job.SortFilter.PaginatedList(ctx, unfilteredJobs, page, orderBy.Field, orderBy.Direction, filter), nil
}

func (r *teamEnvironmentResolver) Job(ctx context.Context, obj *team.TeamEnvironment, name string) (*job.Job, error) {
	return job.Get(ctx, obj.TeamSlug, obj.EnvironmentName, name)
}

func (r *teamInventoryCountsResolver) Jobs(ctx context.Context, obj *team.TeamInventoryCounts) (*job.TeamInventoryCountJobs, error) {
	jobs := job.ListAllForTeam(ctx, obj.TeamSlug, nil, nil)
	running, completed, failed, unknown := job.StateCounts(ctx, jobs)

	return &job.TeamInventoryCountJobs{
		Total:     len(jobs),
		Running:   running,
		Completed: completed,
		Failed:    failed,
		Unknown:   unknown,
		TeamSlug:  obj.TeamSlug,
	}, nil
}

func (r *triggerJobPayloadResolver) Job(ctx context.Context, obj *job.TriggerJobPayload) (*job.Job, error) {
	return job.Get(ctx, obj.TeamSlug, obj.EnvironmentName, obj.JobName)
}

func (r *updateJobPayloadResolver) Job(ctx context.Context, obj *job.UpdateJobPayload) (*job.Job, error) {
	return job.Get(ctx, obj.TeamSlug, obj.EnvironmentName, obj.JobName)
}

func (r *Resolver) DeleteJobPayload() gengql.DeleteJobPayloadResolver {
	return &deleteJobPayloadResolver{r}
}

func (r *Resolver) DeleteJobRunPayload() gengql.DeleteJobRunPayloadResolver {
	return &deleteJobRunPayloadResolver{r}
}

func (r *Resolver) Job() gengql.JobResolver { return &jobResolver{r} }

func (r *Resolver) JobConnection() gengql.JobConnectionResolver { return &jobConnectionResolver{r} }

func (r *Resolver) JobRun() gengql.JobRunResolver { return &jobRunResolver{r} }

func (r *Resolver) TriggerJobPayload() gengql.TriggerJobPayloadResolver {
	return &triggerJobPayloadResolver{r}
}

func (r *Resolver) UpdateJobPayload() gengql.UpdateJobPayloadResolver {
	return &updateJobPayloadResolver{r}
}

type (
	deleteJobPayloadResolver    struct{ *Resolver }
	deleteJobRunPayloadResolver struct{ *Resolver }
	jobResolver                 struct{ *Resolver }
	jobConnectionResolver       struct{ *Resolver }
	jobRunResolver              struct{ *Resolver }
	triggerJobPayloadResolver   struct{ *Resolver }
	updateJobPayloadResolver    struct{ *Resolver }
)
