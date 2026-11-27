package graph

import (
	"context"
	"strings"

	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/graph/apierror"
)

func (r *queryResolver) ViewerAccess(ctx context.Context, checks []*iam.ViewerAccessCheckInput) ([]*iam.ViewerAccessStatus, error) {
	if len(checks) == 0 {
		return []*iam.ViewerAccessStatus{}, nil
	}
	if len(checks) > iam.MaxBatchChecks {
		return nil, apierror.Errorf("A maximum of %d access checks can be evaluated in a single request.", iam.MaxBatchChecks)
	}

	principal, err := iam.PrincipalFromContext(ctx)
	if err != nil {
		return nil, err
	}

	results := make([]*iam.ViewerAccessStatus, len(checks))
	var batchReqs []iam.CheckRequest
	var batchIndices []int

	for i, chk := range checks {
		if chk == nil {
			return nil, apierror.Errorf("Access check item at index %d must not be null.", i)
		}
		permName := strings.TrimSpace(chk.Permission)
		spec, ok := iam.LookupPermission(iam.Permission(permName))
		if !ok {
			return nil, apierror.Errorf("Unknown permission %q.", permName)
		}

		req, immediateStatus := buildPreflightCheck(ctx, spec, chk)
		if immediateStatus != nil {
			results[i] = immediateStatus
			continue
		}

		batchReqs = append(batchReqs, req)
		batchIndices = append(batchIndices, i)
	}

	if len(batchReqs) > 0 {
		decisions, err := iam.EvaluateBatch(ctx, principal, batchReqs)
		if err != nil {
			return nil, err
		}
		for j, dec := range decisions {
			idx := batchIndices[j]
			results[idx] = iam.DecisionToViewerStatus(strings.TrimSpace(checks[idx].Permission), dec)
		}
	}

	return results, nil
}

// !!! WARNING !!!
// The code below was going to be deleted when updating resolvers. It has been copied here so you have
// one last chance to move it out of harms way if you want. There are two reasons this happens:
//  - When renaming or deleting a resolver the old code will be put in here. You can safely delete
//    it when you're done.
//  - You have helper methods in this file. Move them out to keep these resolver files clean.
/*
	func buildPreflightCheck(ctx context.Context, spec iam.PermissionSpec, chk *iam.ViewerAccessCheckInput) (iam.CheckRequest, *iam.ViewerAccessStatus) {
	permStr := strings.TrimSpace(chk.Permission)
	denied := func() (iam.CheckRequest, *iam.ViewerAccessStatus) {
		return iam.CheckRequest{}, &iam.ViewerAccessStatus{
			Permission: permStr,
			Allowed:    false,
			Decision:   iam.ViewerAccessDecisionDenied,
		}
	}
	unresolved := func() (iam.CheckRequest, *iam.ViewerAccessStatus) {
		return iam.CheckRequest{}, &iam.ViewerAccessStatus{
			Permission: permStr,
			Allowed:    false,
			Decision:   iam.ViewerAccessDecisionUnresolvedAttributes,
		}
	}

	if chk.TargetID != nil {
		return buildExistingNodePreflightCheck(ctx, spec, chk, denied)
	}

	// Tenant-only permissions (e.g. teams.create, reconcilers.manage, usersync.read).
	if !spec.SupportsScope(iam.ScopeTeam) {
		return iam.TenantTargetCheck(spec.Permission), nil
	}

	if chk.TeamSlug == nil || *chk.TeamSlug == "" {
		if spec.SupportsScope(iam.ScopeTenant) && !spec.SupportsEnvAttr {
			return iam.TenantTargetCheck(spec.Permission), nil
		}
		return unresolved()
	}

	teamSlug := *chk.TeamSlug
	resName := "prospective"
	hasExplicitName := false
	if chk.ResourceName != nil && strings.TrimSpace(*chk.ResourceName) != "" {
		resName = strings.TrimSpace(*chk.ResourceName)
		hasExplicitName = true
	}

	if !spec.SupportsEnvAttr {
		req, err := iam.TeamTargetCheck(spec.Permission, teamSlug, spec.TargetKind, resName)
		if err != nil {
			return denied()
		}
		return req, nil
	}

	if chk.EnvironmentName == nil || strings.TrimSpace(*chk.EnvironmentName) == "" {
		return unresolved()
	}
	envName := strings.TrimSpace(*chk.EnvironmentName)

	// Two-state updates without targetID must resolve the existing resource server-side;
	// never trust caller-supplied labels for the persisted Before state.
	if spec.TwoStateUpdate {
		if !hasExplicitName {
			return unresolved()
		}
		existingLabels, found := lookupExistingLabelsByCoordinates(ctx, spec.TargetKind, teamSlug, envName, resName)
		if !found {
			return denied()
		}
		var desiredPtr *[]*model.ResourceLabel
		if chk.ProposedLabels != nil {
			desiredPtr = &chk.ProposedLabels
		}
		req, err := iam.UpdateResourceCheck(spec.Permission, teamSlug, envName, spec.TargetKind, resName, existingLabels, desiredPtr, "")
		if err != nil {
			return denied()
		}
		return req, nil
	}

	if chk.ProposedLabels != nil {
		req, err := iam.CreateResourceCheck(spec.Permission, teamSlug, envName, spec.TargetKind, resName, chk.ProposedLabels)
		if err != nil {
			return denied()
		}
		return req, nil
	}

	req, err := iam.UnresolvedLabelsCheck(spec.Permission, teamSlug, envName, spec.TargetKind, resName)
	if err != nil {
		return denied()
	}
	return req, nil
}
func buildExistingNodePreflightCheck(
	ctx context.Context,
	spec iam.PermissionSpec,
	chk *iam.ViewerAccessCheckInput,
	denied func() (iam.CheckRequest, *iam.ViewerAccessStatus),
) (iam.CheckRequest, *iam.ViewerAccessStatus) {
	node, err := ident.GetByIdent(ctx, *chk.TargetID)
	if err != nil || node == nil {
		// Return uniform DENIED so unauthorized callers cannot distinguish hidden targets from non-existent IDs.
		return denied()
	}

	var (
		teamSlug *slug.Slug
		envName  string
		resName  string
		labels   map[string]string
	)

	switch n := node.(type) {
	case *application.Application:
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *job.Job:
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *job.JobRun:
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, n.RawLabels()
	case *secret.Secret:
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *config.Config:
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *postgres.Postgres:
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *postgres.PostgresBackup:
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, map[string]string{}
	case *postgres.PostgresAccess:
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, map[string]string{}
	case *valkey.Valkey:
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *opensearch.OpenSearch:
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *kafkatopic.KafkaTopic:
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *tunnel.Tunnel:
		ts := slug.Slug(n.TeamSlug)
		teamSlug, envName, resName, labels = &ts, n.Environment, n.Name, map[string]string{}
	case *team.Team:
		ts := n.Slug
		teamSlug, resName, labels = &ts, n.Slug.String(), map[string]string{}
	case *team.TeamEnvironment:
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.TeamSlug.String(), map[string]string{}
	case *unleash.UnleashInstance:
		ts := n.TeamSlug
		teamSlug, resName, labels = &ts, n.Name, map[string]string{}
	case *repository.Repository:
		ts := n.TeamSlug
		teamSlug, resName, labels = &ts, n.Name, map[string]string{}
	case *deployment.DeploymentKey:
		ts := n.TeamSlug
		teamSlug, resName, labels = &ts, "deploy-key", map[string]string{}
	case *serviceaccount.ServiceAccount:
		teamSlug, resName, labels = n.TeamSlug, n.Name, map[string]string{}
	case *webhook.WebhookSubscription:
		teamSlug, resName, labels = n.TeamSlug, n.Name, map[string]string{}
	default:
		if !spec.SupportsScope(iam.ScopeTeam) {
			return iam.TenantTargetCheck(spec.Permission), nil
		}
		return denied()
	}

	if teamSlug == nil {
		return iam.TenantTargetCheck(spec.Permission), nil
	}

	if envName == "" {
		req, err := iam.TeamTargetCheck(spec.Permission, *teamSlug, spec.TargetKind, resName)
		if err != nil {
			return denied()
		}
		return req, nil
	}

	if spec.TwoStateUpdate {
		var desiredPtr *[]*model.ResourceLabel
		if chk.ProposedLabels != nil {
			desiredPtr = &chk.ProposedLabels
		}
		req, err := iam.UpdateResourceCheck(spec.Permission, *teamSlug, envName, spec.TargetKind, resName, labels, desiredPtr, "")
		if err != nil {
			return denied()
		}
		return req, nil
	}

	req, err := iam.ExistingResourceCheck(spec.Permission, *teamSlug, envName, spec.TargetKind, resName, labels, "")
	if err != nil {
		return denied()
	}
	return req, nil
}
func lookupExistingLabelsByCoordinates(ctx context.Context, kind iam.TargetKind, teamSlug slug.Slug, envName, name string) (map[string]string, bool) {
	switch kind {
	case application.TargetKindApplication:
		a, err := application.Get(ctx, teamSlug, envName, name)
		if err != nil {
			return nil, false
		}
		return iam.LabelsMap(a.Labels), true
	case job.TargetKindJob:
		j, err := job.Get(ctx, teamSlug, envName, name)
		if err != nil {
			return nil, false
		}
		return iam.LabelsMap(j.Labels), true
	case secret.TargetKindSecret:
		s, err := secret.Get(ctx, teamSlug, envName, name)
		if err != nil {
			return nil, false
		}
		return iam.LabelsMap(s.Labels), true
	case config.TargetKindConfig:
		c, err := config.Get(ctx, teamSlug, envName, name)
		if err != nil {
			return nil, false
		}
		return iam.LabelsMap(c.Labels), true
	case postgres.TargetKindPostgres:
		p, err := postgres.GetPostgres(ctx, teamSlug, envName, name)
		if err != nil {
			return nil, false
		}
		return iam.LabelsMap(p.Labels), true
	case valkey.TargetKindValkey:
		v, err := valkey.Get(ctx, teamSlug, envName, name)
		if err != nil {
			return nil, false
		}
		return iam.LabelsMap(v.Labels), true
	case opensearch.TargetKindOpenSearch:
		o, err := opensearch.Get(ctx, teamSlug, envName, name)
		if err != nil {
			return nil, false
		}
		return iam.LabelsMap(o.Labels), true
	case kafkatopic.TargetKindKafkaTopic:
		k, err := kafkatopic.Get(ctx, teamSlug, envName, name)
		if err != nil {
			return nil, false
		}
		return iam.LabelsMap(k.Labels), true
	default:
		return nil, false
	}
}
*/
