package usersync

import (
	"fmt"

	"github.com/google/uuid"
	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/user"
)

const activityLogResourceTypeUserSync activitylog.ActivityLogEntryResourceType = "USER_SYNC"

const (
	SyncActor         = "user-sync"
	ActionCreateUser  = "CREATE_USER"
	ActionUpdateUser  = "UPDATE_USER"
	ActionDeleteUser  = "DELETE_USER"
	ActionGrantAdmin  = "GRANT_ADMIN"
	ActionRevokeAdmin = "REVOKE_ADMIN"
	actionAssignRole  = "ASSIGN_ROLE"
	actionRevokeRole  = "REVOKE_ROLE"
)

var userSyncActivities = map[activitylog.ActivityLogEntryAction]struct {
	activityType activitylog.ActivityLogActivityType
	message      string
}{
	ActionCreateUser:  {"USER_SYNC_USER_CREATED", "Created user"},
	ActionUpdateUser:  {"USER_SYNC_USER_UPDATED", "Updated user"},
	ActionDeleteUser:  {"USER_SYNC_USER_DELETED", "Deleted user"},
	ActionGrantAdmin:  {"USER_SYNC_ADMIN_GRANTED", "Granted admin access"},
	ActionRevokeAdmin: {"USER_SYNC_ADMIN_REVOKED", "Revoked admin access"},
	actionAssignRole:  {"USER_SYNC_ROLE_ASSIGNED", "Assigned role"},
	actionRevokeRole:  {"USER_SYNC_ROLE_REVOKED", "Revoked role"},
}

func init() {
	for action, activity := range userSyncActivities {
		activitylog.RegisterActivityType(activity.activityType, action, activityLogResourceTypeUserSync,
			activity.message, activitylog.GlobalOnly(), activitylog.WithGroup("User Sync"))
	}
	activitylog.RegisterTransformer(activityLogResourceTypeUserSync, transformUserSyncActivityLogEntry)
}

func transformUserSyncActivityLogEntry(entry activitylog.GenericActivityLogEntry) (activitylog.ActivityLogEntry, error) {
	activity, ok := userSyncActivities[entry.Action]
	if !ok {
		return nil, fmt.Errorf("unsupported user sync activity log action: %q", entry.Action)
	}
	base := userSyncActivityLogEntry{
		GenericActivityLogEntry: entry.WithMessage(activity.message),
		ActivityType:            activity.activityType,
	}
	switch entry.Action {
	case ActionDeleteUser:
		return UserSyncUserDeletedActivityLogEntry{userSyncActivityLogEntry: base}, nil
	case ActionGrantAdmin:
		return UserSyncAdminGrantedActivityLogEntry{userSyncActivityLogEntry: base}, nil
	case ActionRevokeAdmin:
		return UserSyncAdminRevokedActivityLogEntry{userSyncActivityLogEntry: base}, nil
	}
	data, err := activitylog.UnmarshalData[userSyncLogData](entry)
	if err != nil {
		return nil, err
	}
	switch entry.Action {
	case ActionCreateUser:
		return UserSyncUserCreatedActivityLogEntry{
			userSyncActivityLogEntry: base,
			Data:                     &UserSyncUserCreatedActivityLogEntryData{userSyncUserData: data.userSyncUserData},
		}, nil
	case ActionUpdateUser:
		return UserSyncUserUpdatedActivityLogEntry{
			userSyncActivityLogEntry: base,
			Data: &UserSyncUserUpdatedActivityLogEntryData{
				userSyncUserData: data.userSyncUserData,
				OldUserName:      data.OldUserName,
				OldUserEmail:     data.OldUserEmail,
			},
		}, nil
	case actionAssignRole:
		return UserSyncRoleAssignedActivityLogEntry{
			userSyncActivityLogEntry: base,
			Data: &UserSyncRoleAssignedActivityLogEntryData{
				userSyncUserData: data.userSyncUserData,
				RoleName:         data.RoleName,
			},
		}, nil
	case actionRevokeRole:
		return UserSyncRoleRevokedActivityLogEntry{
			userSyncActivityLogEntry: base,
			Data: &UserSyncRoleRevokedActivityLogEntryData{
				userSyncUserData: data.userSyncUserData,
				RoleName:         data.RoleName,
			},
		}, nil
	default:
		return nil, fmt.Errorf("unsupported user sync activity log action: %q", entry.Action)
	}
}

type userSyncActivityLogEntry struct {
	activitylog.GenericActivityLogEntry
	ActivityType activitylog.ActivityLogActivityType `json:"activityType"`
}

type UserSyncUserCreatedActivityLogEntry struct {
	userSyncActivityLogEntry
	Data *UserSyncUserCreatedActivityLogEntryData `json:"data"`
}

type UserSyncUserUpdatedActivityLogEntry struct {
	userSyncActivityLogEntry
	Data *UserSyncUserUpdatedActivityLogEntryData `json:"data"`
}

type UserSyncUserDeletedActivityLogEntry struct {
	userSyncActivityLogEntry
}

type UserSyncAdminGrantedActivityLogEntry struct {
	userSyncActivityLogEntry
}

type UserSyncAdminRevokedActivityLogEntry struct {
	userSyncActivityLogEntry
}

type UserSyncRoleAssignedActivityLogEntry struct {
	userSyncActivityLogEntry
	Data *UserSyncRoleAssignedActivityLogEntryData `json:"data"`
}

type UserSyncRoleRevokedActivityLogEntry struct {
	userSyncActivityLogEntry
	Data *UserSyncRoleRevokedActivityLogEntryData `json:"data"`
}

type userSyncUserData struct {
	UserUUID   uuid.UUID `json:"userID"`
	ExternalID *string   `json:"externalID"`
	UserName   string    `json:"userName"`
	UserEmail  string    `json:"userEmail"`
}

func (d userSyncUserData) UserID() ident.Ident {
	return user.NewIdent(d.UserUUID)
}

type UserSyncUserCreatedActivityLogEntryData struct {
	userSyncUserData
}

type UserSyncUserUpdatedActivityLogEntryData struct {
	userSyncUserData
	OldUserName  *string `json:"oldUserName"`
	OldUserEmail *string `json:"oldUserEmail"`
}

type UserSyncRoleAssignedActivityLogEntryData struct {
	userSyncUserData
	RoleName *string `json:"roleName"`
}

type UserSyncRoleRevokedActivityLogEntryData struct {
	userSyncUserData
	RoleName *string `json:"roleName"`
}

// userSyncLogData is the stored payload used by both GraphQL APIs.
type userSyncLogData struct {
	userSyncUserData
	OldUserName  *string `json:"oldUserName"`
	OldUserEmail *string `json:"oldUserEmail"`
	RoleName     *string `json:"roleName"`
}
