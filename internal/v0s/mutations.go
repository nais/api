package v0s

import (
	"context"
	"errors"
	"strings"

	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/kubernetes/watcher"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/vulnerability"
	"github.com/nais/api/internal/workload/application"
	"github.com/nais/api/internal/workload/job"
	protoapi "github.com/nais/v0s/api/v0s/v1"
)

func writeManager(ctx context.Context, team slug.Slug) (*Manager, error) {
	if err := requireRead(ctx); err != nil {
		return nil, err
	}
	if err := team.Validate(); err != nil {
		return nil, err
	}
	m, _ := ctx.Value(managerKey).(*Manager)
	if m == nil || m.Suppressions == nil {
		return nil, apierror.Errorf("Assessment writes are not configured.")
	}
	return m, nil
}

func SuppressionAccessCheck(ctx context.Context, team slug.Slug, env, name string) (iam.CheckRequest, error) {
	app, err := application.Get(ctx, team, env, name)
	if err != nil && !errors.Is(err, &watcher.ErrorNotFound{}) {
		return iam.CheckRequest{}, err
	}
	j, err := job.Get(ctx, team, env, name)
	if err != nil && !errors.Is(err, &watcher.ErrorNotFound{}) {
		return iam.CheckRequest{}, err
	}
	// Suppression keys do not distinguish applications from jobs.
	switch {
	case app != nil && j == nil:
		return iam.ExistingResourceCheck(vulnerability.PermissionUpdate, team, env, vulnerability.TargetKindVulnerability, name, iam.LabelsMap(app.Labels), "")
	case j != nil && app == nil:
		return iam.ExistingResourceCheck(vulnerability.PermissionUpdate, team, env, vulnerability.TargetKindVulnerability, name, iam.LabelsMap(j.Labels), "")
	default:
		return iam.UnresolvedLabelsCheck(vulnerability.PermissionUpdate, team, env, vulnerability.TargetKindVulnerability, name)
	}
}

func checkSuppressionAccess(ctx context.Context, team slug.Slug, key *protoapi.SuppressionKey) error {
	req, err := SuppressionAccessCheck(ctx, team, key.GetEnvironment(), key.GetWorkload())
	if err != nil {
		return err
	}
	_, err = iam.Check(ctx, req)
	return err
}

func suppressionKey(input *VulnerabilitySuppressionKeyInput) (*protoapi.SuppressionKey, error) {
	if input == nil || strings.TrimSpace(input.Environment) == "" ||
		strings.TrimSpace(input.Workload) == "" || strings.TrimSpace(input.ImageName) == "" ||
		strings.TrimSpace(input.PackageKey) == "" || strings.TrimSpace(input.VulnerabilityIdentifier) == "" {
		return nil, apierror.Errorf("All suppression key fields must be non-empty")
	}
	return &protoapi.SuppressionKey{
		Environment: input.Environment, Workload: input.Workload, ImageName: input.ImageName,
		Package: input.PackageKey, VulnerabilityId: input.VulnerabilityIdentifier,
	}, nil
}

func SetSuppressions(ctx context.Context, input SetVulnerabilitySuppressionsInput) (*SetVulnerabilitySuppressionsPayload, error) {
	if len(input.Items) == 0 {
		return nil, apierror.Errorf("items cannot be empty")
	}
	m, err := writeManager(ctx, input.Team)
	if err != nil {
		return nil, err
	}
	req := &protoapi.SetSuppressionsRequest{
		Team: input.Team.String(), Actor: authz.ActorFromContext(ctx).User.Identity(),
	}
	for _, item := range input.Items {
		if item == nil {
			return nil, apierror.Errorf("suppression item cannot be null")
		}
		if strings.TrimSpace(item.Reason) == "" {
			return nil, apierror.Errorf("reason cannot be empty")
		}
		key, err := suppressionKey(item.Key)
		if err != nil {
			return nil, err
		}
		if err := checkSuppressionAccess(ctx, input.Team, key); err != nil {
			return nil, err
		}
		var state protoapi.SuppressionState
		switch item.State {
		case VulnerabilitySuppressionStateNotAffected:
			state = protoapi.SuppressionState_SUPPRESSION_STATE_NOT_AFFECTED
		case VulnerabilitySuppressionStateFalsePositive:
			state = protoapi.SuppressionState_SUPPRESSION_STATE_FALSE_POSITIVE
		case VulnerabilitySuppressionStateAcceptedRisk:
			state = protoapi.SuppressionState_SUPPRESSION_STATE_ACCEPTED_RISK
		default:
			return nil, apierror.Errorf("invalid suppression state")
		}
		req.Suppressions = append(req.Suppressions, &protoapi.NewSuppression{Key: key, State: state, Detail: item.Reason})
	}
	l, err := fromContext(ctx)
	if err != nil {
		return nil, err
	}
	inventory, err := l.inventory.Load(ctx, struct{}{})
	if err != nil {
		return nil, err
	}
	for _, item := range req.Suppressions {
		key := item.GetKey()
		if _, exists := inventory[workloadKey{key.GetEnvironment(), req.Team, key.GetWorkload()}]; !exists {
			return nil, apierror.Errorf("Cannot assess a workload that does not exist.")
		}
	}
	resp, err := m.Suppressions.SetSuppressions(ctx, req)
	if err != nil {
		return nil, backendError("set v0s suppressions", err)
	}
	result := &SetVulnerabilitySuppressionsPayload{Suppressions: make([]*VulnerabilitySuppression, 0, len(resp.GetSuppressions()))}
	for _, value := range resp.GetSuppressions() {
		s, err := suppression(value)
		if err != nil {
			return nil, err
		}
		recordAssessment(ctx, activitylog.ActivityLogEntryActionUpdated, s)
		result.Suppressions = append(result.Suppressions, s)
	}
	return result, nil
}

func DeleteSuppressions(ctx context.Context, input DeleteVulnerabilitySuppressionsInput) (*DeleteVulnerabilitySuppressionsPayload, error) {
	if len(input.Keys) == 0 {
		return nil, apierror.Errorf("keys cannot be empty")
	}
	m, err := writeManager(ctx, input.Team)
	if err != nil {
		return nil, err
	}
	req := &protoapi.DeleteSuppressionsRequest{Team: input.Team.String()}
	for _, item := range input.Keys {
		key, err := suppressionKey(item)
		if err != nil {
			return nil, err
		}
		if err := checkSuppressionAccess(ctx, input.Team, key); err != nil {
			return nil, err
		}
		req.Keys = append(req.Keys, key)
	}
	resp, err := m.Suppressions.DeleteSuppressions(ctx, req)
	if err != nil {
		return nil, backendError("delete v0s suppressions", err)
	}
	result := &DeleteVulnerabilitySuppressionsPayload{Deleted: make([]*VulnerabilitySuppressionSnapshot, 0, len(resp.GetDeleted()))}
	for _, value := range resp.GetDeleted() {
		s, err := suppression(value)
		if err != nil {
			return nil, err
		}
		recordAssessment(ctx, activitylog.ActivityLogEntryActionDeleted, s)
		result.Deleted = append(result.Deleted, assessmentSnapshot(s))
	}
	return result, nil
}
