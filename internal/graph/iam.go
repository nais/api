package graph

import (
	"context"
	"errors"
	"strings"

	"github.com/nais/api/internal/activitylog/webhook"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/deployment"
	"github.com/nais/api/internal/github/repository"
	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/graph/pagination"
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
	"github.com/nais/api/internal/user"
	"github.com/nais/api/internal/usersync"
	"github.com/nais/api/internal/v0s"
	"github.com/nais/api/internal/vulnerability"
	"github.com/nais/api/internal/workload/application"
	"github.com/nais/api/internal/workload/config"
	"github.com/nais/api/internal/workload/job"
	"github.com/nais/api/internal/workload/secret"
	"github.com/vektah/gqlparser/v2/gqlerror"
)

func accessPermissions(names []string) []iam.Permission {
	permissions := make([]iam.Permission, len(names))
	for i, name := range names {
		permissions[i] = iam.Permission(name)
	}
	return permissions
}

func accessGrantRecipientID(grant *iam.AccessGrant) *ident.Ident {
	switch {
	case grant.UserID != nil:
		return new(user.User{UUID: *grant.UserID}.ID())
	case grant.ServiceAccountID != nil:
		return new((&serviceaccount.ServiceAccount{UUID: *grant.ServiceAccountID}).ID())
	default:
		return nil
	}
}

func accessManagementError(err error) error {
	switch {
	case errors.Is(err, iam.ErrPermissionDenied), errors.Is(err, iam.ErrGrantManagementDenied):
		return apierror.Errorf("You do not have permission to manage access in this scope.")
	case errors.Is(err, iam.ErrRoleNotFound), errors.Is(err, iam.ErrBindingNotFound):
		return apierror.ErrNotFound
	case errors.Is(err, iam.ErrRoleInUse):
		return &gqlerror.Error{
			Message:    "This role has active grants. Revoke them before deleting the role.",
			Extensions: map[string]any{"code": "ROLE_IN_USE"},
		}
	case errors.Is(err, iam.ErrInvalidTarget), errors.Is(err, iam.ErrRoleVisibility),
		errors.Is(err, iam.ErrRoleAlreadyExists), errors.Is(err, iam.ErrPredefinedRole),
		errors.Is(err, iam.ErrExpiredDeadline), errors.Is(err, iam.ErrBindingChanged),
		errors.Is(err, iam.ErrManagedBinding), errors.Is(err, iam.ErrInvalidCondition):
		return apierror.Errorf("%s", err)
	default:
		return err
	}
}

func resolveAccessRecipient(ctx context.Context, id ident.Ident, team *slug.Slug) (iam.AccessGrantRecipient, iam.Principal, error) {
	node, err := ident.GetByIdent(ctx, id)
	if err != nil {
		return nil, iam.Principal{}, err
	}
	switch recipient := node.(type) {
	case *user.User:
		return recipient, iam.UserPrincipal(recipient.UUID, recipient.Email), nil
	case *serviceaccount.ServiceAccount:
		if recipient.TeamSlug != nil && (team == nil || *team != *recipient.TeamSlug) {
			return nil, iam.Principal{}, apierror.Errorf("A team-owned service account can receive grants only in its own team.")
		}
		return recipient, iam.ServiceAccountPrincipal(recipient.UUID, recipient.Name), nil
	default:
		return nil, iam.Principal{}, apierror.Errorf("Choose a user or service account to receive the grants.")
	}
}

func accessGrantSubjects(ctx context.Context, team *slug.Slug, inheritance iam.TeamAccessGrantInheritance, filter *iam.AccessGrantSubjectFilter, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*iam.AccessGrantSubjectConnection, error) {
	actor, err := iam.PrincipalFromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}
	subjects, err := iam.ListAccessGrantSubjects(ctx, actor, team, inheritance, filter, page)
	return subjects, accessManagementError(err)
}

func recipientAccessGrants(ctx context.Context, recipient iam.Principal, team *slug.Slug, first *int, after *pagination.Cursor, last *int, before *pagination.Cursor) (*iam.AccessGrantConnection, error) {
	actor, err := iam.PrincipalFromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.ParsePage(first, after, last, before)
	if err != nil {
		return nil, err
	}
	grants, err := iam.ListRecipientGrants(ctx, actor, iam.RecipientGrantScope{
		Principal: recipient, Scope: iam.AccessScope(nil, team), Team: team,
	})
	if err != nil {
		return nil, accessManagementError(err)
	}
	return grants.Connection(page), nil
}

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

	resName := ""
	if chk.ResourceName != nil {
		resName = strings.TrimSpace(*chk.ResourceName)
	}
	scoped := func(teamSlug *slug.Slug) (iam.CheckRequest, *iam.ViewerAccessStatus) {
		req, err := iam.ScopedTargetCheck(spec.Permission, teamSlug, resName)
		if err != nil {
			return denied()
		}
		return req, nil
	}

	if spec.TargetKind == deployment.TargetKindDeployKey {
		if chk.TeamSlug == nil || *chk.TeamSlug == "" {
			return unresolved()
		}
		req, err := deployment.DeployKeyCheck(spec.Permission, *chk.TeamSlug)
		if err != nil {
			return denied()
		}
		return req, nil
	}

	if !spec.SupportsScope(iam.ScopeTeam) {
		return scoped(nil)
	}

	if chk.TeamSlug == nil || *chk.TeamSlug == "" {
		if spec.SupportsScope(iam.ScopeTenant) && (!spec.SupportsEnvAttr || spec.Permission == serviceaccount.PermissionWorkloadBindingsManage) {
			return scoped(nil)
		}
		return unresolved()
	}

	teamSlug := *chk.TeamSlug
	if spec.TargetKind == team.TargetKindTeam || spec.TargetKind == unleash.TargetKindUnleash {
		resName = teamSlug.String()
	}

	if !spec.SupportsEnvAttr {
		return scoped(&teamSlug)
	}

	if chk.EnvironmentName == nil || strings.TrimSpace(*chk.EnvironmentName) == "" {
		if spec.Permission == team.PermissionUpdate {
			return scoped(&teamSlug)
		}
		return unresolved()
	}
	envName := strings.TrimSpace(*chk.EnvironmentName)

	if spec.Permission == kafkatopic.PermissionCredentialsCreate {
		req, err := kafkatopic.CredentialAccessCheck(ctx, teamSlug, envName)
		if err != nil {
			return denied()
		}
		return req, nil
	}
	if resName == "" {
		return unresolved()
	}

	switch spec.Permission {
	case postgres.PermissionAccessGrant, vulnerability.PermissionUpdate,
		valkey.PermissionCredentialsCreate, valkey.PermissionMaintenanceStart,
		opensearch.PermissionCredentialsCreate, opensearch.PermissionMaintenanceStart:
		req, err := specialResourceCheck(ctx, spec.Permission, teamSlug, envName, resName)
		if err != nil {
			return denied()
		}
		return req, nil
	}

	if spec.TwoStateUpdate {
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

	switch spec.Permission {
	case application.PermissionDelete, application.PermissionRestart,
		job.PermissionDelete, job.PermissionTrigger,
		secret.PermissionDelete, secret.PermissionReadValues,
		config.PermissionDelete, postgres.PermissionDelete, valkey.PermissionDelete, opensearch.PermissionDelete:
		labels, found := lookupExistingLabelsByCoordinates(ctx, spec.TargetKind, teamSlug, envName, resName)
		if !found {
			return denied()
		}
		req, err := iam.ExistingResourceCheck(spec.Permission, teamSlug, envName, spec.TargetKind, resName, labels, "")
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

func specialResourceCheck(ctx context.Context, perm iam.Permission, teamSlug slug.Slug, environment, name string) (iam.CheckRequest, error) {
	switch perm {
	case postgres.PermissionAccessGrant:
		return postgres.AccessCheck(teamSlug, environment, name)
	case vulnerability.PermissionUpdate:
		return v0s.SuppressionAccessCheck(ctx, teamSlug, environment, name)
	case opensearch.PermissionCredentialsCreate, opensearch.PermissionMaintenanceStart:
		return opensearch.AivenServiceCheck(ctx, perm, teamSlug, environment, name)
	case valkey.PermissionCredentialsCreate, valkey.PermissionMaintenanceStart:
		return valkey.AivenServiceCheck(ctx, perm, teamSlug, environment, name)
	default:
		return iam.CheckRequest{}, iam.ErrInvalidTarget
	}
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
		if spec.Permission == vulnerability.PermissionUpdate {
			kind = vulnerability.TargetKindVulnerability
		}
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *job.Job:
		kind = job.TargetKindJob
		if spec.Permission == vulnerability.PermissionUpdate {
			kind = vulnerability.TargetKindVulnerability
		}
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
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.PostgresName, map[string]string{}
	case *valkey.Valkey:
		kind = valkey.TargetKindValkey
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *opensearch.OpenSearch:
		kind = opensearch.TargetKindOpenSearch
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *kafkatopic.KafkaTopic:
		if spec.Permission == kafkatopic.PermissionCredentialsCreate {
			return denied()
		}
		kind = kafkatopic.TargetKindKafkaTopic
		ts := n.TeamSlug
		teamSlug, envName, resName, labels = &ts, n.EnvironmentName, n.Name, iam.LabelsMap(n.Labels)
	case *tunnel.Tunnel:
		kind = tunnel.TargetKindTunnel
		ts := slug.Slug(n.TeamSlug)
		teamSlug, envName, resName, labels = &ts, n.Environment, n.Name, map[string]string{}
	case *team.Team:
		if spec.TargetKind == deployment.TargetKindDeployKey {
			req, err := deployment.DeployKeyCheck(spec.Permission, n.Slug)
			if err != nil {
				return denied()
			}
			return req, nil
		}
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
		teamSlug, resName, labels = &ts, ts.String(), map[string]string{}
	case *repository.Repository:
		kind = repository.TargetKindRepository
		ts := n.TeamSlug
		teamSlug, resName, labels = &ts, n.Name, map[string]string{}
	case *deployment.DeploymentKey:
		if spec.TargetKind != deployment.TargetKindDeployKey {
			return denied()
		}
		req, err := deployment.DeployKeyCheck(spec.Permission, n.TeamSlug)
		if err != nil {
			return denied()
		}
		return req, nil
	case *serviceaccount.ServiceAccount:
		kind = serviceaccount.TargetKindServiceAccount
		teamSlug, resName, labels = n.TeamSlug, n.Name, map[string]string{}
		if spec.Permission == serviceaccount.PermissionWorkloadBindingsManage && teamSlug != nil {
			if chk.EnvironmentName == nil || strings.TrimSpace(*chk.EnvironmentName) == "" {
				return iam.CheckRequest{}, &iam.ViewerAccessStatus{Permission: string(spec.Permission), Decision: iam.ViewerAccessDecisionUnresolvedAttributes}
			}
			envName = strings.TrimSpace(*chk.EnvironmentName)
		}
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

	if teamSlug == nil || envName == "" {
		req, err := iam.ScopedTargetCheck(spec.Permission, teamSlug, resName)
		if err != nil {
			return denied()
		}
		return req, nil
	}

	switch spec.Permission {
	case postgres.PermissionAccessGrant, vulnerability.PermissionUpdate,
		valkey.PermissionCredentialsCreate, valkey.PermissionMaintenanceStart,
		opensearch.PermissionCredentialsCreate, opensearch.PermissionMaintenanceStart:
		req, err := specialResourceCheck(ctx, spec.Permission, *teamSlug, envName, resName)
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
