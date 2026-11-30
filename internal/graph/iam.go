package graph

import (
	"context"
	"strings"

	"github.com/nais/api/internal/activitylog/webhook"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/deployment"
	"github.com/nais/api/internal/github/repository"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/persistence/kafkatopic"
	"github.com/nais/api/internal/persistence/opensearch"
	"github.com/nais/api/internal/persistence/postgres"
	"github.com/nais/api/internal/persistence/valkey"
	"github.com/nais/api/internal/reconciler"
	"github.com/nais/api/internal/serviceaccount"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/team"
	"github.com/nais/api/internal/tunnel"
	"github.com/nais/api/internal/unleash"
	"github.com/nais/api/internal/usersync"
	"github.com/nais/api/internal/workload/application"
	"github.com/nais/api/internal/workload/config"
	"github.com/nais/api/internal/workload/job"
	"github.com/nais/api/internal/workload/secret"
)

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
		return denied()
	}

	var (
		kind     iam.TargetKind
		teamSlug *slug.Slug
		envName  string
		resName  string
		labels   map[string]string
	)

	switch n := node.(type) {
	case *application.Application:
		kind = application.TargetKindApplication
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *job.Job:
		kind = job.TargetKindJob
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *job.JobRun:
		if spec.Permission != job.PermissionDelete {
			return denied()
		}
		kind = job.TargetKindJob
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, n.RawLabels()
	case *secret.Secret:
		kind = secret.TargetKindSecret
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *config.Config:
		kind = config.TargetKindConfig
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *postgres.Postgres:
		kind = postgres.TargetKindPostgres
		switch spec.Permission {
		case postgres.PermissionAccessGrant:
			kind = postgres.TargetKindPostgresAccess
		case postgres.PermissionBackupsCreate:
			kind = postgres.TargetKindPostgresBackup
		}
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *postgres.PostgresBackup:
		kind = postgres.TargetKindPostgresBackup
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, map[string]string{}
	case *postgres.PostgresAccess:
		kind = postgres.TargetKindPostgresAccess
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, map[string]string{}
	case *valkey.Valkey:
		kind = valkey.TargetKindValkey
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *opensearch.OpenSearch:
		kind = opensearch.TargetKindOpenSearch
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *kafkatopic.KafkaTopic:
		kind = kafkatopic.TargetKindKafkaTopic
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *tunnel.Tunnel:
		kind = tunnel.TargetKindTunnel
		ts := slug.Slug(n.TeamSlug)
		teamSlug, envName, resName, labels = &ts, n.Environment, n.Name, map[string]string{}
	case *team.Team:
		kind = team.TargetKindTeam
		ts := n.Slug
		teamSlug, resName, labels = &ts, n.Slug.String(), map[string]string{}
	case *team.TeamEnvironment:
		if spec.Permission != team.PermissionUpdate {
			return denied()
		}
		kind = team.TargetKindTeam
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.TeamSlug.String(), map[string]string{}
	case *unleash.UnleashInstance:
		kind = unleash.TargetKindUnleash
		ts := n.TeamSlug
		teamSlug, resName, labels = &ts, n.Name, map[string]string{}
	case *repository.Repository:
		kind = repository.TargetKindRepository
		ts := n.TeamSlug
		teamSlug, resName, labels = &ts, n.Name, map[string]string{}
	case *deployment.DeploymentKey:
		kind = deployment.TargetKindDeployKey
		ts := n.TeamSlug
		teamSlug, resName, labels = &ts, "deploy-key", map[string]string{}
	case *serviceaccount.ServiceAccount:
		kind = serviceaccount.TargetKindServiceAccount
		teamSlug, resName, labels = n.TeamSlug, n.Name, map[string]string{}
	case *webhook.WebhookSubscription:
		kind = webhook.TargetKindWebhook
		teamSlug, resName, labels = n.TeamSlug, n.Name, map[string]string{}
	case *reconciler.Reconciler, *reconciler.ReconcilerError:
		kind = reconciler.TargetKindReconciler
	case usersync.UserSyncLogEntry:
		kind = usersync.TargetKindUserSync
	default:
		return denied()
	}

	if kind != spec.TargetKind {
		return denied()
	}

	if teamSlug == nil {
		return iam.TenantTargetCheck(spec.Permission), nil
	}

	if envName == "" {
		req, err := iam.TeamTargetCheck(spec.Permission, *teamSlug, kind, resName)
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
		req, err := iam.UpdateResourceCheck(spec.Permission, *teamSlug, envName, kind, resName, labels, desiredPtr, "")
		if err != nil {
			return denied()
		}
		return req, nil
	}

	req, err := iam.ExistingResourceCheck(spec.Permission, *teamSlug, envName, kind, resName, labels, "")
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
