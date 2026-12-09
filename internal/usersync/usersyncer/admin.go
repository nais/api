package usersyncer

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/user"
	"github.com/nais/api/internal/usersync/usersyncsql"
)

const SyncTimeout = 5 * time.Minute

var ErrInvalidAdminUser = apierror.Errorf("Admin group membership can only be managed for users in the tenant directory.")

// SetAdmin changes direct admin group membership and updates the user's local admin flag.
func (s *Usersynchronizer) SetAdmin(ctx context.Context, target *user.User, admin bool) error {
	ctx, cancel := context.WithTimeout(ctx, SyncTimeout)
	defer cancel()

	if target.ExternalID == "" || (target.Source != nil && *target.Source != user.UserSourceTenant) {
		return ErrInvalidAdminUser
	}
	email, err := s.directory.AdminCandidate(ctx, target.ExternalID, admin)
	if err != nil {
		return err
	}
	if !strings.HasSuffix(strings.ToLower(email), "@"+strings.ToLower(s.tenantDomain)) {
		return ErrInvalidAdminUser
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
		return s.directory.UpdateAdminGroup(ctx, target.ExternalID, email, admin)
	})
}
