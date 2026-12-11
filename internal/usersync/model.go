package usersync

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/usersync/usersyncsql"
	"k8s.io/utils/ptr"
)

type UserSyncLogEntry interface {
	model.Node
	GetUUID() uuid.UUID
	IsUserSyncLogEntry()
}

type (
	UserSyncLogEntryConnection = pagination.Connection[UserSyncLogEntry]
	UserSyncLogEntryEdge       = pagination.Edge[UserSyncLogEntry]
)

type userSyncLogEntry struct {
	CreatedAt time.Time   `json:"createdAt"`
	Message   string      `json:"message"`
	UserID    ident.Ident `json:"userID"`
	UserName  string      `json:"userName"`
	UserEmail string      `json:"userEmail"`
	UUID      uuid.UUID   `json:"-"`
}

func (userSyncLogEntry) IsNode()             {}
func (userSyncLogEntry) IsUserSyncLogEntry() {}
func (l *userSyncLogEntry) GetUUID() uuid.UUID {
	return l.UUID
}

func (l userSyncLogEntry) ID() ident.Ident {
	return newIdent(l.UUID)
}

type UserCreatedUserSyncLogEntry struct {
	userSyncLogEntry
}

type UserDeletedUserSyncLogEntry struct {
	userSyncLogEntry
}

type UserUpdatedUserSyncLogEntry struct {
	userSyncLogEntry
	OldUserName  string `json:"oldUserName"`
	OldUserEmail string `json:"oldUserEmail"`
}

type RoleAssignedUserSyncLogEntry struct {
	userSyncLogEntry
	RoleName string `json:"roleName"`
}

type RoleRevokedUserSyncLogEntry struct {
	userSyncLogEntry
	RoleName string `json:"roleName"`
}

func toGraphUserSyncLogEntry(row *usersyncsql.ActivityLogEntry) (UserSyncLogEntry, error) {
	data, err := activitylog.UnmarshalData[userSyncLogData](activitylog.GenericActivityLogEntry{Data: row.Data})
	if err != nil {
		return nil, err
	}
	entry := userSyncLogEntry{
		UUID:      row.ID,
		CreatedAt: row.CreatedAt.Time,
		Message:   userSyncActivities[activitylog.ActivityLogEntryAction(row.Action)].message,
		UserID:    newIdent(data.UserUUID),
		UserName:  data.UserName,
		UserEmail: data.UserEmail,
	}

	switch row.Action {
	case ActionCreateUser:
		return &UserCreatedUserSyncLogEntry{
			userSyncLogEntry: entry,
		}, nil
	case ActionUpdateUser:
		return &UserUpdatedUserSyncLogEntry{
			userSyncLogEntry: entry,
			OldUserName:      ptr.Deref(data.OldUserName, "unknown"),
			OldUserEmail:     ptr.Deref(data.OldUserEmail, "unknown"),
		}, nil
	case ActionDeleteUser:
		return &UserDeletedUserSyncLogEntry{
			userSyncLogEntry: entry,
		}, nil
	case actionAssignRole, ActionGrantAdmin:
		entry.Message = userSyncActivities[actionAssignRole].message
		return &RoleAssignedUserSyncLogEntry{
			userSyncLogEntry: entry,
			RoleName:         ptr.Deref(data.RoleName, "unknown"),
		}, nil
	case actionRevokeRole, ActionRevokeAdmin:
		entry.Message = userSyncActivities[actionRevokeRole].message
		return &RoleRevokedUserSyncLogEntry{
			userSyncLogEntry: entry,
			RoleName:         ptr.Deref(data.RoleName, "unknown"),
		}, nil
	default:
		return nil, fmt.Errorf("unsupported user sync log entry action: %q", row.Action)
	}
}
