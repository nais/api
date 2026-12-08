package usersyncer

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/user"
	"github.com/nais/api/internal/usersync/usersyncsql"
	admindirectoryv1 "google.golang.org/api/admin/directory/v1"
	"google.golang.org/api/googleapi"
)

const SyncTimeout = 5 * time.Minute

// SetAdmin changes direct Google group membership and updates the user's local admin flag.
func (s *Usersynchronizer) SetAdmin(ctx context.Context, target *user.User, admin bool) error {
	ctx, cancel := context.WithTimeout(ctx, SyncTimeout)
	defer cancel()

	const invalidUser = "Admin group membership can only be managed for users in the tenant's Google Directory."
	if target.ExternalID == "" || (target.Source != nil && *target.Source != user.UserSourceTenant) {
		return apierror.Errorf(invalidUser)
	}
	directoryUser, err := s.service.Users.Get(target.ExternalID).Context(ctx).Do()
	if hasGoogleStatus(err, http.StatusNotFound) {
		return apierror.Errorf(invalidUser)
	}
	if err != nil {
		return fmt.Errorf("look up user in Google Directory: %w", err)
	}
	if directoryUser.Id != target.ExternalID || !strings.HasSuffix(strings.ToLower(directoryUser.PrimaryEmail), "@"+strings.ToLower(s.tenantDomain)) {
		return apierror.Errorf(invalidUser)
	}

	if admin {
		if directoryUser.Suspended || directoryUser.Archived {
			return apierror.Errorf("Global admin access can only be granted to active users.")
		}
		if s.userGroupPrefix != "" {
			membership, err := s.service.Members.HasMember(s.userGroupPrefix+"@"+s.tenantDomain, directoryUser.Id).Context(ctx).Do()
			if err != nil {
				return fmt.Errorf("check membership in the user sync group: %w", err)
			}
			if !membership.IsMember {
				return apierror.Errorf("Global admin access can only be granted to members of the user sync group.")
			}
		}
	}

	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.querier.WithTx(tx)
		if err := q.LockAdminUpdates(ctx); err != nil {
			return fmt.Errorf("lock admin updates: %w", err)
		}
		updated, err := q.SetGlobalAdmin(ctx, usersyncsql.SetGlobalAdminParams{
			ID: target.UUID, ExternalID: target.ExternalID, Admin: admin,
		})
		if err != nil {
			return fmt.Errorf("set user admin status: %w", err)
		}
		if updated == 0 {
			return apierror.Errorf("The specified user no longer matches the directory account.")
		}
		return s.updateAdminGroup(ctx, directoryUser, admin)
	})
}

func (s *Usersynchronizer) updateAdminGroup(ctx context.Context, directoryUser *admindirectoryv1.User, admin bool) error {
	group := s.adminGroupEmail()
	if admin {
		_, err := s.service.Members.Insert(group, &admindirectoryv1.Member{
			Email: directoryUser.PrimaryEmail,
			Role:  "MEMBER",
		}).Context(ctx).Do()
		if err != nil && !hasGoogleStatus(err, http.StatusConflict) {
			return fmt.Errorf("add member to the Google admin group: %w", err)
		}
	} else if err := s.service.Members.Delete(group, directoryUser.Id).Context(ctx).Do(); err != nil && !hasGoogleStatus(err, http.StatusNotFound) {
		return fmt.Errorf("remove member from the Google admin group: %w", err)
	}

	return nil
}

func (s *Usersynchronizer) adminGroupEmail() string {
	return s.adminGroupPrefix + "@" + s.tenantDomain
}

func hasGoogleStatus(err error, status int) bool {
	var googleError *googleapi.Error
	return errors.As(err, &googleError) && googleError.Code == status
}
