package feature

import (
	"context"
	"fmt"

	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/auth/authz"
)

const settingsResourceType activitylog.ActivityLogEntryResourceType = "FEATURE_SETTINGS"

func init() {
	activitylog.RegisterTransformer(settingsResourceType, func(entry activitylog.GenericActivityLogEntry) (activitylog.ActivityLogEntry, error) {
		if entry.Action != activitylog.ActivityLogEntryActionUpdated {
			return nil, fmt.Errorf("unsupported feature settings activity log entry action: %q", entry.Action)
		}
		data, err := activitylog.UnmarshalData[FeatureSettingsUpdatedActivityLogEntryData](entry)
		if err != nil {
			return nil, err
		}
		return FeatureSettingsUpdatedActivityLogEntry{
			GenericActivityLogEntry: entry.WithMessage(fmt.Sprintf("Updated feature settings for %s", entry.ResourceName)),
			Data:                    data,
		}, nil
	})

	activitylog.RegisterActivityType(
		"FEATURE_SETTINGS_UPDATED",
		activitylog.ActivityLogEntryActionUpdated,
		settingsResourceType,
		"Triggered when tenant feature settings change.",
		activitylog.GlobalOnly(),
		activitylog.IgnoreWebhook(),
	)
}

type FeatureSettingsUpdatedActivityLogEntry struct {
	activitylog.GenericActivityLogEntry
	Data *FeatureSettingsUpdatedActivityLogEntryData `json:"data"`
}

type FeatureSettingsUpdatedActivityLogEntryData struct {
	UpdatedFields []*FeatureSettingsUpdatedField `json:"updatedFields"`
}

type FeatureSettingsUpdatedField struct {
	Field    string  `json:"field"`
	OldValue *string `json:"oldValue"`
	NewValue *string `json:"newValue"`
}

func RecordSettingsUpdate(ctx context.Context, actor authz.AuthenticatedUser, name, environment string, fields ...*FeatureSettingsUpdatedField) error {
	if len(fields) == 0 {
		return nil
	}
	return activitylog.Create(ctx, activitylog.CreateInput{
		Action:          activitylog.ActivityLogEntryActionUpdated,
		Actor:           actor,
		ResourceType:    settingsResourceType,
		ResourceName:    name,
		EnvironmentName: &environment,
		Data:            FeatureSettingsUpdatedActivityLogEntryData{UpdatedFields: fields},
	})
}
