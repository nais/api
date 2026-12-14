package zitadeldirectory

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nais/api/internal/usersync/usersyncer"
	"github.com/sirupsen/logrus"
	"github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/object/v2"
	zitadelgrpcuser "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/user/v2"
)

type Directory struct {
	Client             zitadelgrpcuser.UserServiceClient
	OrganizationID     string
	NaisOrganizationID string
	IDP                string
	TenantDomain       string
	Log                logrus.FieldLogger
}

func (s *Directory) ExportTenantUsers(ctx context.Context, users []usersyncer.Profile) error {
	var exportErr error
	start := time.Now()
	defer func() {
		s.Log.WithField("duration", time.Since(start).String()).Debugf("Zitadel user sync done")
	}()

	limit, offset := uint32(250), uint64(0)
	existingUsers := make(map[string]*zitadelgrpcuser.User)

	for {
		resp, err := s.Client.ListUsers(ctx, &zitadelgrpcuser.ListUsersRequest{
			Query: &object.ListQuery{
				Offset: offset,
				Limit:  limit,
			},
			Queries: []*zitadelgrpcuser.SearchQuery{
				{
					Query: &zitadelgrpcuser.SearchQuery_TypeQuery{
						TypeQuery: &zitadelgrpcuser.TypeQuery{Type: zitadelgrpcuser.Type_TYPE_HUMAN},
					},
				},
				{
					Query: &zitadelgrpcuser.SearchQuery_OrganizationIdQuery{
						OrganizationIdQuery: &zitadelgrpcuser.OrganizationIdQuery{
							OrganizationId: s.OrganizationID,
						},
					},
				},
				{
					Query: &zitadelgrpcuser.SearchQuery_StateQuery{
						StateQuery: &zitadelgrpcuser.StateQuery{State: zitadelgrpcuser.UserState_USER_STATE_ACTIVE},
					},
				},
			},
			SortingColumn: zitadelgrpcuser.UserFieldName_USER_FIELD_NAME_EMAIL,
		})
		if err != nil {
			return fmt.Errorf("list users: %w", err)
		}

		for _, user := range resp.Result {
			if user.GetHuman() == nil {
				exportErr = errors.Join(exportErr, fmt.Errorf("user %q is not human", user.UserId))
				continue
			}

			existingUsers[user.UserId] = user
		}
		if len(resp.Result) < int(limit) {
			break
		}

		offset += uint64(limit)
	}
	for _, profile := range users {
		if u, exists := existingUsers[profile.ExternalID]; exists {
			name := u.GetHuman().GetProfile().GetDisplayName()
			guName := profile.GivenName + " " + profile.FamilyName
			email := u.GetHuman().GetEmail().GetEmail()

			if name != guName || email != profile.Email {
				log := s.Log.WithFields(logrus.Fields{
					"name":      guName,
					"email":     profile.Email,
					"old_name":  name,
					"old_email": email,
				})
				log.Debugf("update user in Zitadel")
				_, err := s.Client.UpdateHumanUser(ctx, &zitadelgrpcuser.UpdateHumanUserRequest{
					UserId:   profile.ExternalID,
					Username: &profile.Email,
					Profile: &zitadelgrpcuser.SetHumanProfile{
						GivenName:   profile.GivenName,
						FamilyName:  profile.FamilyName,
						DisplayName: &guName,
					},
					Email: &zitadelgrpcuser.SetHumanEmail{
						Email: profile.Email,
						Verification: &zitadelgrpcuser.SetHumanEmail_IsVerified{
							IsVerified: true,
						},
					},
				})
				if err != nil {
					log.WithError(err).Errorf("update user in Zitadel")
					exportErr = errors.Join(exportErr, err)
				}
			}

			delete(existingUsers, profile.ExternalID)
			continue
		}

		log := s.Log.WithFields(logrus.Fields{
			"given_name":  profile.GivenName,
			"family_name": profile.FamilyName,
			"email":       profile.Email,
		})
		log.Debugf("add user to Zitadel")
		_, err := s.Client.AddHumanUser(ctx, &zitadelgrpcuser.AddHumanUserRequest{
			UserId:   &profile.ExternalID,
			Username: &profile.Email,
			Email: &zitadelgrpcuser.SetHumanEmail{
				Email: profile.Email,
				Verification: &zitadelgrpcuser.SetHumanEmail_IsVerified{
					IsVerified: true,
				},
			},
			Organization: &object.Organization{
				Org: &object.Organization_OrgDomain{
					OrgDomain: s.TenantDomain,
				},
			},
			Profile: &zitadelgrpcuser.SetHumanProfile{
				GivenName:   profile.GivenName,
				FamilyName:  profile.FamilyName,
				DisplayName: new(profile.GivenName + " " + profile.FamilyName),
			},
			IdpLinks: []*zitadelgrpcuser.IDPLink{
				{
					IdpId:    s.IDP,
					UserId:   profile.ExternalID,
					UserName: profile.Email,
				},
			},
		})
		if err != nil {
			log.WithError(err).Errorf("add user to Zitadel")
			exportErr = errors.Join(exportErr, err)
			continue
		}
	}

	for userID, user := range existingUsers {
		log := s.Log.WithFields(logrus.Fields{
			"user_id": userID,
			"name":    user.GetHuman().GetProfile().GetDisplayName(),
			"email":   user.GetHuman().GetEmail().GetEmail(),
		})
		log.Debugf("delete user from Zitadel")
		if _, err := s.Client.DeleteUser(ctx, &zitadelgrpcuser.DeleteUserRequest{UserId: userID}); err != nil {
			log.WithError(err).Errorf("delete user from Zitadel")
			exportErr = errors.Join(exportErr, err)
		}
	}
	return exportErr
}
