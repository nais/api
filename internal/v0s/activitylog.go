package v0s

import (
	"context"
	"fmt"
	"time"

	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/slug"
	"github.com/sirupsen/logrus"
)

const (
	activityLogResourceType                   activitylog.ActivityLogEntryResourceType = "VULNERABILITY_SUPPRESSION"
	activityLogEntryResourceTypeVulnerability activitylog.ActivityLogEntryResourceType = "VULNERABILITY"
)

func init() {
	activitylog.RegisterTransformer(activityLogResourceType, func(entry activitylog.GenericActivityLogEntry) (activitylog.ActivityLogEntry, error) {
		data, err := activitylog.UnmarshalData[VulnerabilitySuppressionActivityLogEntryData](entry)
		if err != nil {
			return nil, err
		}
		var message string
		switch entry.Action {
		case activitylog.ActivityLogEntryActionUpdated:
			message = "Updated vulnerability assessment"
		case activitylog.ActivityLogEntryActionDeleted:
			message = "Deleted vulnerability assessment"
		default:
			return nil, fmt.Errorf("unsupported vulnerability assessment activity: %q", entry.Action)
		}
		return VulnerabilitySuppressionActivityLogEntry{
			GenericActivityLogEntry: entry.WithMessage(message), Data: data,
		}, nil
	})
	activitylog.RegisterActivityType("VULNERABILITY_SUPPRESSION_UPDATED", activitylog.ActivityLogEntryActionUpdated,
		activityLogResourceType, "A workload vulnerability assessment was set.", activitylog.IgnoreWebhook())
	activitylog.RegisterActivityType("VULNERABILITY_SUPPRESSION_DELETED", activitylog.ActivityLogEntryActionDeleted,
		activityLogResourceType, "A workload vulnerability assessment was deleted.", activitylog.IgnoreWebhook())

	activitylog.RegisterTransformer(activityLogEntryResourceTypeVulnerability, transformImageVulnerabilityActivityLogEntry)
	activitylog.RegisterActivityType(
		"VULNERABILITY_UPDATED",
		activitylog.ActivityLogEntryActionUpdated,
		activityLogEntryResourceTypeVulnerability,
		"Triggered when a vulnerability finding is updated by a user.",
		activitylog.IgnoreWebhook(),
	)
}

type VulnerabilitySuppressionActivityLogEntry struct {
	activitylog.GenericActivityLogEntry
	Data *VulnerabilitySuppressionActivityLogEntryData `json:"data"`
}

type VulnerabilitySuppressionActivityLogEntryData struct {
	Assessment *VulnerabilitySuppressionSnapshot `json:"assessment"`
}

type VulnerabilitySuppressionSnapshot struct {
	TeamSlug                slug.Slug                     `json:"team"`
	EnvironmentName         string                        `json:"environment"`
	WorkloadName            string                        `json:"workload"`
	ImageName               string                        `json:"imageName"`
	PackageKey              string                        `json:"packageKey"`
	VulnerabilityIdentifier string                        `json:"vulnerabilityIdentifier"`
	State                   VulnerabilitySuppressionState `json:"state"`
	Reason                  string                        `json:"reason"`
	UpdatedBy               string                        `json:"updatedBy"`
	UpdatedAt               time.Time                     `json:"updatedAt"`
}

func recordAssessment(ctx context.Context, action activitylog.ActivityLogEntryAction, assessment *VulnerabilitySuppression) {
	if err := activitylog.Create(ctx, activitylog.CreateInput{
		Action: action, Actor: authz.ActorFromContext(ctx).User,
		ResourceType: activityLogResourceType, ResourceName: assessment.Workload,
		TeamSlug: &assessment.Team, EnvironmentName: &assessment.Environment,
		Data: VulnerabilitySuppressionActivityLogEntryData{Assessment: assessmentSnapshot(assessment)},
	}); err != nil {
		logrus.WithContext(ctx).WithError(err).WithFields(logrus.Fields{
			"action":      action,
			"team":        assessment.Team,
			"environment": assessment.Environment,
			"workload":    assessment.Workload,
		}).Error("unable to create vulnerability assessment activity log entry")
	}
}

func assessmentSnapshot(assessment *VulnerabilitySuppression) *VulnerabilitySuppressionSnapshot {
	return &VulnerabilitySuppressionSnapshot{
		TeamSlug: assessment.Team, EnvironmentName: assessment.Environment, WorkloadName: assessment.Workload,
		ImageName: assessment.ImageName, PackageKey: assessment.PackageKey, VulnerabilityIdentifier: assessment.VulnerabilityIdentifier,
		State: assessment.State, Reason: assessment.Reason, UpdatedBy: assessment.UpdatedBy, UpdatedAt: assessment.UpdatedAt,
	}
}

func transformImageVulnerabilityActivityLogEntry(entry activitylog.GenericActivityLogEntry) (activitylog.ActivityLogEntry, error) {
	switch entry.Action {
	case activitylog.ActivityLogEntryActionUpdated:
		data, err := activitylog.UnmarshalData[VulnerabilityActivityLogEntryData](entry)
		if err != nil {
			return nil, fmt.Errorf("failed to unmarshal vulnerability updated activity log entry data: %w", err)
		}
		return VulnerabilityUpdatedActivityLogEntry{
			GenericActivityLogEntry: entry.WithMessage("Updated vulnerability"),
			Data:                    data,
		}, nil
	default:
		return nil, fmt.Errorf("unsupported vulnerability activity log entry action: %q", entry.Action)
	}
}

type VulnerabilityUpdatedActivityLogEntry struct {
	activitylog.GenericActivityLogEntry
	Data *VulnerabilityActivityLogEntryData `json:"data"`
}

type VulnerabilityActivityLogEntryData struct {
	Identifier          string                         `json:"identifier"`
	Severity            ImageVulnerabilitySeverity     `json:"severity"`
	Package             string                         `json:"package"`
	PreviousSuppression *ImageVulnerabilitySuppression `json:"previousSuppression,omitempty"`
	NewSuppression      *ImageVulnerabilitySuppression `json:"newSuppression,omitempty"`
}
