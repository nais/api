package usersyncer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nais/api/internal/user"
	"github.com/nais/api/internal/usersync"
	"github.com/nais/api/internal/usersync/usersyncsql"
	"github.com/sirupsen/logrus"
	"go.opentelemetry.io/otel"
)

// Profile is the identity shared between directories.
type Profile struct {
	ExternalID, Email               string
	FullName, GivenName, FamilyName string
}

// UserSource returns a complete snapshot; a failed read must return an error.
type UserSource interface {
	Users(context.Context) ([]Profile, error)
}

type TenantDirectory interface {
	UserSource
	AdminIDs(context.Context) ([]string, error)
	AdminCandidate(ctx context.Context, id string, grant bool) (email string, err error)
	UpdateAdminGroup(ctx context.Context, id, email string, admin bool) error
}

// TenantExporter reconciles the destination against the complete tenant snapshot.
type TenantExporter interface {
	ExportTenantUsers(context.Context, []Profile) error
}

type Usersynchronizer struct {
	pool           *pgxpool.Pool
	querier        *usersyncsql.Queries
	tenantDomain   string
	directory      TenantDirectory
	log            logrus.FieldLogger
	naisUserSource UserSource
	exporter       TenantExporter
	metrics        *syncMetrics
}

type userMap struct {
	byID         map[uuid.UUID]*usersyncsql.User
	byExternalID map[string]*usersyncsql.User
	byEmail      map[string]*usersyncsql.User
}

type UserChanges struct {
	Created, Updated, Deleted     int
	AdminGrants, AdminRevocations int
}

type SyncResult struct {
	// Counts are nil if a complete snapshot was not available for the source.
	TenantUsers, NaisUsers *int
	// Changes only counts committed database changes.
	Changes UserChanges
}

func New(pool *pgxpool.Pool, tenantDomain string, directory TenantDirectory, naisUserSource UserSource, exporter TenantExporter, log logrus.FieldLogger) (*Usersynchronizer, error) {
	metrics, err := newSyncMetrics(otel.Meter("nais_usersync"))
	if err != nil {
		return nil, fmt.Errorf("set up user sync metrics: %w", err)
	}
	return &Usersynchronizer{
		pool:           pool,
		querier:        usersyncsql.New(pool),
		tenantDomain:   tenantDomain,
		directory:      directory,
		log:            log,
		naisUserSource: naisUserSource,
		exporter:       exporter,
		metrics:        metrics,
	}, nil
}

// Sync fetches tenant users from the configured directory, optionally restricted to a group,
// and, when configured, active nais.io users. Both complete snapshots are fetched before changing
// the API database. Users are created or updated, and users absent from both
// sources are removed. Only tenant users are synchronized to the export destination.
//
// The directory's admin group determines who has the admin role in Nais API.
func (s *Usersynchronizer) Sync(ctx context.Context) (result SyncResult, err error) {
	var export sync.WaitGroup
	defer export.Wait()
	// Record the API run before waiting for the independent tenant export.
	start := time.Now()
	defer func() { s.metrics.recordRun(ctx, start, time.Now(), err == nil) }()

	tenantUsers, err := s.directory.Users(ctx)
	if err != nil {
		return result, fmt.Errorf("get users from tenant directory: %w", err)
	}

	var naisUsers []Profile
	if s.naisUserSource != nil {
		naisUsers, err = s.naisUserSource.Users(ctx)
		if err != nil {
			return result, fmt.Errorf("get nais.io users: %w", err)
		}
		result.NaisUsers = new(len(naisUsers))
		s.metrics.recordSnapshot(ctx, "nais_io", *result.NaisUsers)
	}
	result.TenantUsers = new(len(tenantUsers))
	s.metrics.recordTenantSnapshot(ctx, *result.TenantUsers)

	if s.exporter != nil {
		export.Go(func() {
			err := s.exporter.ExportTenantUsers(ctx, tenantUsers)
			if err != nil {
				s.log.WithError(err).Error("export tenant users")
			}
			s.metrics.exportRuns.Add(ctx, 1, resultAttr(err == nil))
		})
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return result, fmt.Errorf("begin transaction: %w", err)
	}
	defer func() {
		if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			s.log.WithError(err).Error("roll back user sync")
		}
	}()
	querier := s.querier.WithTx(tx)
	// Serialize with mutations before taking any user row locks or reading the admin group.
	if err := querier.LockAdminUpdates(ctx); err != nil {
		return result, fmt.Errorf("lock admin updates: %w", err)
	}

	users, err := getUsers(ctx, querier)
	if err != nil {
		return result, fmt.Errorf("get existing users: %w", err)
	}

	tenantUserMap := make(map[string]*usersyncsql.User)
	var changes UserChanges
	for _, profile := range tenantUsers {
		stored, err := s.syncProfile(ctx, querier, profile, user.UserSourceTenant, users, &changes)
		if err != nil {
			return result, err
		}
		tenantUserMap[profile.ExternalID] = stored
	}
	for _, profile := range naisUsers {
		if _, err := s.syncProfile(ctx, querier, profile, user.UserSourceNais, users, &changes); err != nil {
			return result, err
		}
	}

	if err := deleteUnknownUsers(ctx, querier, users.byID); err != nil {
		return result, err
	}
	changes.Deleted = len(users.byID)
	if err := assignAdmins(ctx, querier, s.directory, tenantUserMap, &changes, s.log); err != nil {
		return result, err
	}
	if err := tx.Commit(ctx); err != nil {
		return result, err
	}
	s.metrics.recordChanges(ctx, changes)
	result.Changes = changes
	return result, nil
}

func (s *Usersynchronizer) syncProfile(ctx context.Context, querier usersyncsql.Querier, profile Profile, source user.UserSource, users *userMap, changes *UserChanges) (*usersyncsql.User, error) {
	user, created, err := getOrCreateUser(ctx, querier, profile, source, users)
	if err != nil {
		return nil, fmt.Errorf("get or create user %q: %w", profile.Email, err)
	}

	if created {
		changes.Created++
	}
	outdated, profileChanged := userIsOutdated(user, profile, source)
	if outdated {
		if err := querier.Update(ctx, usersyncsql.UpdateParams{
			ID:         user.ID,
			Name:       profile.FullName,
			Email:      profile.Email,
			ExternalID: profile.ExternalID,
			Source:     new(string(source)),
		}); err != nil {
			return nil, fmt.Errorf("update user %q: %w", profile.Email, err)
		}
		changes.Updated++
	}

	if profileChanged {
		if err := querier.CreateLogEntry(ctx, usersyncsql.CreateLogEntryParams{
			Actor:        usersync.SyncActor,
			Action:       usersync.ActionUpdateUser,
			UserID:       user.ID,
			ExternalID:   &profile.ExternalID,
			UserName:     profile.FullName,
			UserEmail:    profile.Email,
			OldUserName:  &user.Name,
			OldUserEmail: &user.Email,
		}); err != nil {
			return nil, fmt.Errorf("record profile update for user %q: %w", profile.Email, err)
		}
	}

	// Only users absent from both complete snapshots are deleted.
	delete(users.byID, user.ID)
	return user, nil
}

func AssignDefaultPermissionsToUser(ctx context.Context, querier usersyncsql.Querier, userID uuid.UUID) error {
	defaultUserRoles := []string{
		"Team creator",
	}
	for _, roleName := range defaultUserRoles {
		if err := querier.AssignGlobalRole(ctx, usersyncsql.AssignGlobalRoleParams{
			UserID:   userID,
			RoleName: roleName,
		}); err != nil {
			return err
		}
	}
	return nil
}

// deleteUnknownUsers deletes API users absent from the complete source snapshots.
func deleteUnknownUsers(ctx context.Context, querier usersyncsql.Querier, unknownUsers map[uuid.UUID]*usersyncsql.User) error {
	for _, user := range unknownUsers {
		if err := querier.Delete(ctx, user.ID); err != nil {
			return fmt.Errorf("delete user %q: %w", user.Email, err)
		}
		if err := querier.CreateLogEntry(ctx, usersyncsql.CreateLogEntryParams{
			Actor:     usersync.SyncActor,
			Action:    usersync.ActionDeleteUser,
			UserID:    user.ID,
			UserName:  user.Name,
			UserEmail: user.Email,
		}); err != nil {
			return fmt.Errorf("record deletion of user %q: %w", user.Email, err)
		}
	}

	return nil
}

// assignAdmins reconciles admin access with the tenant's admin group.
func assignAdmins(ctx context.Context, querier usersyncsql.Querier, directory TenantDirectory, tenantUsers map[string]*usersyncsql.User, changes *UserChanges, log logrus.FieldLogger) error {
	ids, err := directory.AdminIDs(ctx)
	if err != nil {
		return err
	}

	admins := make(map[uuid.UUID]*usersyncsql.User)
	for _, id := range ids {
		if admin, ok := tenantUsers[id]; ok {
			admins[admin.ID] = admin
		} else {
			log.WithField("external_id", id).Debug("admin group member is not a synced tenant user")
		}
	}
	existingAdmins, err := querier.ListGlobalAdmins(ctx)
	if err != nil {
		return err
	}

	for _, existingAdmin := range existingAdmins {
		if _, shouldBeAdmin := admins[existingAdmin.ID]; !shouldBeAdmin {
			log.WithField("email", existingAdmin.Email).Infof("revoke admin role")
			if err := querier.RevokeGlobalAdmin(ctx, existingAdmin.ID); err != nil {
				return err
			}
			changes.AdminRevocations++

			if err := querier.CreateLogEntry(ctx, usersyncsql.CreateLogEntryParams{
				Actor:     usersync.SyncActor,
				Action:    usersync.ActionRevokeAdmin,
				UserID:    existingAdmin.ID,
				UserName:  existingAdmin.Name,
				UserEmail: existingAdmin.Email,
				RoleName:  new("Admin"),
			}); err != nil {
				return fmt.Errorf("record admin role revocation for user %q: %w", existingAdmin.Email, err)
			}
		}
	}

	for _, admin := range admins {
		if admin.Admin {
			continue
		}
		log.WithField("email", admin.Email).Infof("assign admin role")
		if err := querier.AssignGlobalAdmin(ctx, admin.ID); err != nil {
			return err
		}
		changes.AdminGrants++

		if err := querier.CreateLogEntry(ctx, usersyncsql.CreateLogEntryParams{
			Actor:     usersync.SyncActor,
			Action:    usersync.ActionGrantAdmin,
			UserID:    admin.ID,
			UserName:  admin.Name,
			UserEmail: admin.Email,
			RoleName:  new("Admin"),
		}); err != nil {
			return fmt.Errorf("record admin role assignment for user %q: %w", admin.Email, err)
		}
	}

	return nil
}

// userIsOutdated reports whether the user needs an update and whether that update changes the profile.
func userIsOutdated(user *usersyncsql.User, profile Profile, source user.UserSource) (outdated, profileChanged bool) {
	profileChanged = user.Name != profile.FullName || !strings.EqualFold(user.Email, profile.Email) || user.ExternalID != profile.ExternalID
	outdated = profileChanged || user.Source == nil || *user.Source != string(source)
	return outdated, profileChanged
}

// getOrCreateUser matches globally unique email addresses across user sources.
func getOrCreateUser(ctx context.Context, querier usersyncsql.Querier, remote Profile, source user.UserSource, existingUsers *userMap) (*usersyncsql.User, bool, error) {
	if existingUser, exists := existingUsers.byEmail[remote.Email]; exists {
		return existingUser, false, nil
	}

	// Preserve the existing support for email changes without losing roles or sessions.
	if existingUser, exists := existingUsers.byExternalID[remote.ExternalID]; exists {
		return existingUser, false, nil
	}

	createdUser, err := querier.Create(ctx, usersyncsql.CreateParams{
		Name:       remote.FullName,
		Email:      remote.Email,
		ExternalID: remote.ExternalID,
		Source:     new(string(source)),
	})
	if err != nil {
		return nil, false, err
	}

	if source == user.UserSourceTenant {
		if err := AssignDefaultPermissionsToUser(ctx, querier, createdUser.ID); err != nil {
			return nil, false, err
		}
	}

	if err := querier.CreateLogEntry(ctx, usersyncsql.CreateLogEntryParams{
		Actor:      usersync.SyncActor,
		Action:     usersync.ActionCreateUser,
		UserID:     createdUser.ID,
		ExternalID: &createdUser.ExternalID,
		UserName:   createdUser.Name,
		UserEmail:  createdUser.Email,
	}); err != nil {
		return nil, false, fmt.Errorf("record user creation: %w", err)
	}

	return createdUser, true, nil
}

// getUsers return a collection of maps of users by ID, external ID and email.
func getUsers(ctx context.Context, querier usersyncsql.Querier) (*userMap, error) {
	users, err := querier.List(ctx)
	if err != nil {
		return nil, err
	}
	ret := &userMap{
		byID:         make(map[uuid.UUID]*usersyncsql.User),
		byExternalID: make(map[string]*usersyncsql.User),
		byEmail:      make(map[string]*usersyncsql.User),
	}
	for _, user := range users {
		ret.byID[user.ID] = user
		ret.byExternalID[user.ExternalID] = user
		ret.byEmail[user.Email] = user
	}

	return ret, nil
}
