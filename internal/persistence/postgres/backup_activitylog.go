package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/slug"
)

const (
	ActivityLogEntryResourceTypePostgresBackup activitylog.ActivityLogEntryResourceType = "POSTGRES_BACKUP"
	activityLogEntryActionDownloadCreated      activitylog.ActivityLogEntryAction       = "DOWNLOAD_CREATED"
)

type PostgresBackupActivityLogEntry struct {
	activitylog.GenericActivityLogEntry
}

type PostgresBackupDownloadCreatedActivityLogEntryData struct {
	FileCount int       `json:"fileCount"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func init() {
	activitylog.RegisterTransformer(ActivityLogEntryResourceTypePostgresBackup, func(entry activitylog.GenericActivityLogEntry) (activitylog.ActivityLogEntry, error) {
		switch entry.Action {
		case activitylog.ActivityLogEntryActionCreated:
			return PostgresBackupActivityLogEntry{entry.WithMessage("Requested a standalone Postgres backup")}, nil
		case activityLogEntryActionDeletionRequested:
			return PostgresBackupActivityLogEntry{entry.WithMessage("Requested deletion of a standalone Postgres backup")}, nil
		case activityLogEntryActionDownloadCreated:
			message := "Generated download URLs for a standalone Postgres backup"
			if len(entry.Data) > 0 {
				data, err := activitylog.UnmarshalData[PostgresBackupDownloadCreatedActivityLogEntryData](entry)
				if err != nil {
					return nil, fmt.Errorf("transforming Postgres backup download data: %w", err)
				}
				message = fmt.Sprintf("Generated download URLs for %d files of a standalone Postgres backup, valid until %s", data.FileCount, data.ExpiresAt.UTC().Format(time.RFC3339))
			}
			return PostgresBackupActivityLogEntry{entry.WithMessage(message)}, nil
		default:
			return nil, fmt.Errorf("unsupported Postgres backup activity log action: %q", entry.Action)
		}
	})
	activitylog.RegisterActivityType("POSTGRES_BACKUP_CREATED", activitylog.ActivityLogEntryActionCreated, ActivityLogEntryResourceTypePostgresBackup, "Triggered when a standalone Postgres backup is requested.")
	activitylog.RegisterActivityType("POSTGRES_BACKUP_DELETION_REQUESTED", activityLogEntryActionDeletionRequested, ActivityLogEntryResourceTypePostgresBackup, "Triggered when deletion of a standalone Postgres backup is requested.")
	activitylog.RegisterActivityType("POSTGRES_BACKUP_DOWNLOAD_CREATED", activityLogEntryActionDownloadCreated, ActivityLogEntryResourceTypePostgresBackup, "Triggered when temporary download URLs are generated for a standalone Postgres backup.")
}

func logPostgresBackupChange(ctx context.Context, action activitylog.ActivityLogEntryAction, teamSlug slug.Slug, environment, name string, data any) error {
	return activitylog.Create(ctx, activitylog.CreateInput{
		Action:          action,
		Actor:           authz.ActorFromContext(ctx).User,
		ResourceType:    ActivityLogEntryResourceTypePostgresBackup,
		ResourceName:    name,
		Data:            data,
		EnvironmentName: &environment,
		TeamSlug:        &teamSlug,
	})
}
