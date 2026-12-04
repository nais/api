package iam

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/nais/api/internal/activitylog"
)

const accessGrantResourceType activitylog.ActivityLogEntryResourceType = "ACCESS_GRANT"

var grantActivity = map[activitylog.ActivityLogEntryAction]struct {
	activity    activitylog.ActivityLogActivityType
	description string
	verb        string
}{
	activitylog.ActivityLogEntryActionAdded:   {"ACCESS_GRANT_ADDED", "An access role was granted.", "Granted %s to %s"},
	activitylog.ActivityLogEntryActionUpdated: {"ACCESS_GRANT_UPDATED", "An access grant was updated.", "Updated the %s grant for %s"},
	activitylog.ActivityLogEntryActionRemoved: {"ACCESS_GRANT_REVOKED", "An access grant was revoked.", "Revoked the %s grant for %s"},
}

func init() {
	for action, event := range grantActivity {
		activitylog.RegisterActivityType(event.activity, action, accessGrantResourceType, event.description, activitylog.IgnoreWebhook())
	}
	activitylog.RegisterTransformer(accessGrantResourceType, func(entry activitylog.GenericActivityLogEntry) (activitylog.ActivityLogEntry, error) {
		event, ok := grantActivity[entry.Action]
		if !ok {
			return nil, fmt.Errorf("unsupported access grant activity action: %q", entry.Action)
		}
		data, err := activitylog.UnmarshalData[AccessGrantActivityLogEntryData](entry)
		if err != nil {
			return nil, err
		}
		return AccessGrantActivityLogEntry{
			GenericActivityLogEntry: entry.WithMessage(fmt.Sprintf(event.verb, entry.ResourceName, data.RecipientIdentity)),
			Data:                    data,
		}, nil
	})
}

type AccessGrantActivityLogEntry struct {
	activitylog.GenericActivityLogEntry
	Data *AccessGrantActivityLogEntryData
}

type AccessGrantActivityLogEntryData struct {
	RecipientIdentity string `json:"recipientIdentity"`
}

type grantActivityActor string

func (a grantActivityActor) Identity() string { return string(a) }

func recordGrantActivity(ctx context.Context, actor Principal, action activitylog.ActivityLogEntryAction, scope RecipientGrantScope, roleID uuid.UUID) error {
	role, err := GetRole(ctx, roleID)
	if err != nil {
		return err
	}
	recipient := scope.Principal.Identity
	if scope.Audience != "" {
		recipient = scope.Audience.label()
	}
	return activitylog.Create(ctx, activitylog.CreateInput{
		Action:       action,
		Actor:        grantActivityActor(actor.Identity),
		ResourceType: accessGrantResourceType,
		ResourceName: role.Name,
		TeamSlug:     scope.Team,
		Data:         &AccessGrantActivityLogEntryData{RecipientIdentity: recipient},
	})
}
