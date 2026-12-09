package team

import (
	"fmt"

	"github.com/google/uuid"
	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/user"
)

const (
	activityLogEntryResourceTypeTeam           activitylog.ActivityLogEntryResourceType = "TEAM"
	activityLogEntryActionCreateDeleteKey      activitylog.ActivityLogEntryAction       = "CREATE_DELETE_KEY"
	activityLogEntryActionConfirmDeleteKey     activitylog.ActivityLogEntryAction       = "CONFIRM_DELETE_KEY"
	activityLogEntryActionChangeMembershipType activitylog.ActivityLogEntryAction       = "SET_MEMBER_ROLE"
	activityLogEntryActionUpdateEnvironment    activitylog.ActivityLogEntryAction       = "UPDATE_ENVIRONMENT"
)

func init() {
	activitylog.RegisterTransformer(activityLogEntryResourceTypeTeam, func(entry activitylog.GenericActivityLogEntry) (activitylog.ActivityLogEntry, error) {
		switch entry.Action {
		case activitylog.ActivityLogEntryActionCreated:
			return TeamCreatedActivityLogEntry{
				GenericActivityLogEntry: entry.WithMessage("Created team"),
			}, nil
		case activitylog.ActivityLogEntryActionUpdated:
			data, err := activitylog.TransformData(entry, func(data *TeamUpdatedActivityLogEntryData) *TeamUpdatedActivityLogEntryData {
				if len(data.UpdatedFields) == 0 {
					return &TeamUpdatedActivityLogEntryData{}
				}
				return data
			})
			if err != nil {
				return nil, err
			}

			return TeamUpdatedActivityLogEntry{
				GenericActivityLogEntry: entry.WithMessage("Updated team"),
				Data:                    data,
			}, nil
		case activityLogEntryActionCreateDeleteKey:
			return TeamCreateDeleteKeyActivityLogEntry{
				GenericActivityLogEntry: entry.WithMessage("Create delete key"),
			}, nil
		case activityLogEntryActionConfirmDeleteKey:
			return TeamConfirmDeleteKeyActivityLogEntry{
				GenericActivityLogEntry: entry.WithMessage("Confirm delete key"),
			}, nil
		case activitylog.ActivityLogEntryActionAdded:
			data, err := activitylog.TransformData(entry, func(data *TeamMemberAddedActivityLogEntryData) *TeamMemberAddedActivityLogEntryData {
				return data
			})
			if err != nil {
				return nil, err
			}
			return TeamMemberAddedActivityLogEntry{
				GenericActivityLogEntry: entry.WithMessage("Add member"),
				Data:                    data,
			}, nil
		case activitylog.ActivityLogEntryActionRemoved:
			data, err := activitylog.TransformData(entry, func(data *TeamMemberRemovedActivityLogEntryData) *TeamMemberRemovedActivityLogEntryData {
				return data
			})
			if err != nil {
				return nil, err
			}
			return TeamMemberRemovedActivityLogEntry{
				GenericActivityLogEntry: entry.WithMessage("Remove member"),
				Data:                    data,
			}, nil
		case activityLogEntryActionChangeMembershipType:
			data, err := activitylog.TransformData(entry, func(data *TeamMembershipTypeChangedActivityLogEntryData) *TeamMembershipTypeChangedActivityLogEntryData {
				return data
			})
			if err != nil {
				return nil, err
			}
			return TeamMembershipTypeChangedActivityLogEntry{
				GenericActivityLogEntry: entry.WithMessage("Changed membership type"),
				Data:                    data,
			}, nil
		case activityLogEntryActionUpdateEnvironment:
			data, err := activitylog.TransformData(entry, func(data *TeamEnvironmentUpdatedActivityLogEntryData) *TeamEnvironmentUpdatedActivityLogEntryData {
				return data
			})
			if err != nil {
				return nil, err
			}

			return TeamEnvironmentUpdatedActivityLogEntry{
				GenericActivityLogEntry: entry.WithMessage("Update environment"),
				Data:                    data,
			}, nil
		default:
			return nil, fmt.Errorf("unsupported team activity log entry action: %q", entry.Action)
		}
	})

	activitylog.RegisterActivityType(
		"TEAM_CREATED",
		activitylog.ActivityLogEntryActionCreated,
		activityLogEntryResourceTypeTeam,
		"Triggered when a team is created.",
		activitylog.GlobalOnly(),
	)
	activitylog.RegisterActivityType(
		"TEAM_UPDATED",
		activitylog.ActivityLogEntryActionUpdated,
		activityLogEntryResourceTypeTeam,
		"Triggered when a team is updated.",
	)
	activitylog.RegisterActivityType(
		"TEAM_CREATE_DELETE_KEY",
		activityLogEntryActionCreateDeleteKey,
		activityLogEntryResourceTypeTeam,
		"Triggered when a delete key is created for a team.",
	)
	activitylog.RegisterActivityType(
		"TEAM_CONFIRM_DELETE_KEY",
		activityLogEntryActionConfirmDeleteKey,
		activityLogEntryResourceTypeTeam,
		"Triggered when a delete key is confirmed for a team; team deletion is pending.",
		activitylog.GlobalOnly(),
	)
	activitylog.RegisterActivityType(
		"TEAM_MEMBER_ADDED",
		activitylog.ActivityLogEntryActionAdded,
		activityLogEntryResourceTypeTeam,
		"Triggered when a member is added to a team.",
	)
	activitylog.RegisterActivityType(
		"TEAM_MEMBER_REMOVED",
		activitylog.ActivityLogEntryActionRemoved,
		activityLogEntryResourceTypeTeam,
		"Triggered when a member is removed from a team.",
	)
	activitylog.RegisterActivityType(
		"TEAM_MEMBER_SET_ROLE",
		activityLogEntryActionChangeMembershipType,
		activityLogEntryResourceTypeTeam,
		"Triggered when a user's team membership type changes.",
	)
	activitylog.RegisterActivityType(
		"TEAM_ENVIRONMENT_UPDATED",
		activityLogEntryActionUpdateEnvironment,
		activityLogEntryResourceTypeTeam,
		"Triggered when a team's environment is updated.",
	)
}

type TeamCreatedActivityLogEntry struct {
	activitylog.GenericActivityLogEntry
}

type TeamUpdatedActivityLogEntry struct {
	activitylog.GenericActivityLogEntry
	Data *TeamUpdatedActivityLogEntryData `json:"data"`
}

type TeamUpdatedActivityLogEntryData struct {
	UpdatedFields []*TeamUpdatedActivityLogEntryDataUpdatedField `json:"updatedFields"`
}

type TeamUpdatedActivityLogEntryDataUpdatedField struct {
	Field    string  `json:"field"`
	OldValue *string `json:"oldValue"`
	NewValue *string `json:"newValue"`
}

type TeamConfirmDeleteKeyActivityLogEntry struct {
	activitylog.GenericActivityLogEntry
}

type TeamCreateDeleteKeyActivityLogEntry struct {
	activitylog.GenericActivityLogEntry
}

type TeamMemberAddedActivityLogEntry struct {
	activitylog.GenericActivityLogEntry
	Data *TeamMemberAddedActivityLogEntryData `json:"data"`
}

type TeamMemberAddedActivityLogEntryData struct {
	MembershipType TeamMembershipType `json:"role"` // Keep the stored audit data and webhook payload compatible.
	UserUUID       uuid.UUID          `json:"userID"`
	UserEmail      string             `json:"userEmail"`
}

func (t TeamMemberAddedActivityLogEntryData) Role() TeamMembershipType { return t.MembershipType }

func (t TeamMemberAddedActivityLogEntryData) UserID() ident.Ident {
	return user.NewIdent(t.UserUUID)
}

type TeamMemberRemovedActivityLogEntry struct {
	activitylog.GenericActivityLogEntry
	Data *TeamMemberRemovedActivityLogEntryData `json:"data"`
}

type TeamMemberRemovedActivityLogEntryData struct {
	UserUUID  uuid.UUID `json:"userID"`
	UserEmail string    `json:"userEmail"`
}

func (t TeamMemberRemovedActivityLogEntryData) UserID() ident.Ident {
	return user.NewIdent(t.UserUUID)
}

type TeamMembershipTypeChangedActivityLogEntry struct {
	activitylog.GenericActivityLogEntry
	Data *TeamMembershipTypeChangedActivityLogEntryData `json:"data"`
}

type TeamMembershipTypeChangedActivityLogEntryData struct {
	MembershipType TeamMembershipType `json:"role"`
	UserUUID       uuid.UUID          `json:"userID"`
	UserEmail      string             `json:"userEmail"`
}

func (t TeamMembershipTypeChangedActivityLogEntryData) UserID() ident.Ident {
	return user.NewIdent(t.UserUUID)
}

type TeamEnvironmentUpdatedActivityLogEntry struct {
	activitylog.GenericActivityLogEntry
	Data *TeamEnvironmentUpdatedActivityLogEntryData `json:"data"`
}

type TeamEnvironmentUpdatedActivityLogEntryData struct {
	UpdatedFields []*TeamEnvironmentUpdatedActivityLogEntryDataUpdatedField `json:"updatedFields"`
}

type TeamEnvironmentUpdatedActivityLogEntryDataUpdatedField struct {
	Field    string  `json:"field"`
	OldValue *string `json:"oldValue"`
	NewValue *string `json:"newValue"`
}
