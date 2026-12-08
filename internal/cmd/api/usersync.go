package api

import (
	"context"
	"encoding/base64"
	"fmt"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nais/api/internal/leaderelection"
	"github.com/nais/api/internal/usersync/usersyncer"
	"github.com/sirupsen/logrus"
	"github.com/zitadel/zitadel-go/v3/pkg/client"
	"github.com/zitadel/zitadel-go/v3/pkg/client/middleware"
	zitadeluser "github.com/zitadel/zitadel-go/v3/pkg/client/user/v2"
	"github.com/zitadel/zitadel-go/v3/pkg/client/zitadel"
)

const usersyncInterval = 15 * time.Minute

func newUsersyncer(ctx context.Context, pool *pgxpool.Pool, cfg *Config, log logrus.FieldLogger) (*usersyncer.Usersynchronizer, error) {
	if !cfg.Usersync.Enabled {
		log.Warningf("usersync is not enabled")
		return nil, nil
	}

	var zw *usersyncer.ZitadelWrapper
	if cfg.Zitadel.NaisOrganizationID != "" && (cfg.Zitadel.Domain == "" || cfg.Zitadel.Key == "" || cfg.Zitadel.IDPID == "") {
		return nil, fmt.Errorf("nais.io user sync requires Zitadel domain, key and IDP ID")
	}
	if cfg.Zitadel.Domain != "" && cfg.Zitadel.Key != "" && cfg.Zitadel.IDPID != "" {
		key, err := base64.StdEncoding.DecodeString(cfg.Zitadel.Key)
		if err != nil {
			return nil, err
		}

		zc, err := zitadeluser.NewClient(ctx, "https://"+cfg.Zitadel.Domain, cfg.Zitadel.Domain+":443",
			[]string{oidc.ScopeOpenID, client.ScopeZitadelAPI()},
			zitadel.WithJWTProfileTokenSource(middleware.JWTProfileFromFileData(ctx, key)))
		if err != nil {
			return nil, err
		}

		zw = &usersyncer.ZitadelWrapper{
			Client:             zc,
			IDP:                cfg.Zitadel.IDPID,
			OrganizationID:     cfg.Zitadel.OrganizationID,
			NaisOrganizationID: cfg.Zitadel.NaisOrganizationID,
		}
	}

	return usersyncer.NewFromConfig(ctx, pool, cfg.Usersync.ServiceAccount, cfg.Usersync.SubjectEmail, cfg.TenantDomain, cfg.Usersync.AdminGroupPrefix, cfg.Usersync.UserGroupPrefix, zw, log)
}

func runUsersync(ctx context.Context, us *usersyncer.Usersynchronizer, log logrus.FieldLogger) error {
	for {
		func() {
			if !leaderelection.IsLeader() {
				log.Debug("not leader, skipping usersync")
				return
			}

			log.Debugf("starting usersync...")

			ctx, cancel := context.WithTimeout(ctx, usersyncer.SyncTimeout)
			defer cancel()

			start := time.Now()
			result, err := us.Sync(ctx)
			fields := logrus.Fields{
				"duration":      time.Since(start),
				"success":       err == nil,
				"users_created": result.Changes.Created,
				"users_updated": result.Changes.Updated,
				"users_deleted": result.Changes.Deleted,
			}
			if result.GoogleUsers != nil {
				fields["google_users"] = *result.GoogleUsers
			}
			if result.NaisUsers != nil {
				fields["nais_io_users"] = *result.NaisUsers
			}
			if err != nil {
				log.WithError(err).Errorf("sync users")
			}

			log.WithFields(fields).Infof("usersync complete")
		}()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(usersyncInterval):
		}
	}
}
