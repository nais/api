package googledirectory

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/usersync/usersyncer"
	"github.com/sirupsen/logrus"
	admindirectoryv1 "google.golang.org/api/admin/directory/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/impersonate"
	"google.golang.org/api/option"
)

type Directory struct {
	service          *admindirectoryv1.Service
	adminGroupPrefix string
	userGroupPrefix  string
	tenantDomain     string
	log              logrus.FieldLogger
}

func New(service *admindirectoryv1.Service, tenantDomain, adminGroupPrefix, userGroupPrefix string, log logrus.FieldLogger) *Directory {
	return &Directory{
		service:          service,
		tenantDomain:     tenantDomain,
		adminGroupPrefix: adminGroupPrefix,
		userGroupPrefix:  userGroupPrefix,
		log:              log,
	}
}

func NewFromConfig(ctx context.Context, serviceAccount, subjectEmail, tenantDomain, adminGroupPrefix, userGroupPrefix string, log logrus.FieldLogger) (*Directory, error) {
	ts, err := impersonate.CredentialsTokenSource(ctx, impersonate.CredentialsConfig{
		Scopes: []string{
			admindirectoryv1.AdminDirectoryUserReadonlyScope,
			admindirectoryv1.AdminDirectoryGroupScope,
		},
		Subject:         subjectEmail,
		TargetPrincipal: serviceAccount,
	})
	if err != nil {
		return nil, fmt.Errorf("create token source: %w", err)
	}

	srv, err := admindirectoryv1.NewService(ctx, option.WithTokenSource(ts))
	if err != nil {
		return nil, fmt.Errorf("create admin directory client: %w", err)
	}

	return New(srv, tenantDomain, adminGroupPrefix, userGroupPrefix, log), nil
}

func (s *Directory) AdminIDs(ctx context.Context) ([]string, error) {
	adminGroup := s.adminGroupEmail()
	groupMembers, err := listActiveGroupUsers(ctx, s.service.Members, adminGroup)
	if err != nil {
		if hasGoogleStatus(err, http.StatusNotFound) {
			// Treat a missing group as empty, revoking admin access for all users.
			s.log.WithField("group_name", adminGroup).Warnf("api admins group does not exist")
			return nil, nil
		}

		return nil, fmt.Errorf("list members in api admins group: %w", err)
	}

	var ids []string
	for _, member := range groupMembers {
		ids = append(ids, member.Id)
	}
	return ids, nil
}

func listActiveGroupUsers(ctx context.Context, svc *admindirectoryv1.MembersService, group string) ([]*admindirectoryv1.Member, error) {
	var members []*admindirectoryv1.Member
	err := svc.List(group).IncludeDerivedMembership(true).Pages(ctx, func(page *admindirectoryv1.Members) error {
		for _, member := range page.Members {
			if member.Type == "USER" && member.Status == "ACTIVE" {
				members = append(members, member)
			}
		}
		return nil
	})
	return members, err
}

func (s *Directory) Users(ctx context.Context) ([]usersyncer.Profile, error) {
	var allowedIDs map[string]struct{}
	if s.userGroupPrefix != "" {
		group := s.userGroupPrefix + "@" + s.tenantDomain
		members, err := listActiveGroupUsers(ctx, s.service.Members, group)
		if err != nil {
			// A failed lookup is not an empty snapshot: that would delete users.
			return nil, fmt.Errorf("list members in user sync group %q: %w", group, err)
		}
		allowedIDs = make(map[string]struct{}, len(members))
		for _, member := range members {
			allowedIDs[member.Id] = struct{}{}
		}
	}

	users := make([]usersyncer.Profile, 0)
	callback := func(fragments *admindirectoryv1.Users) error {
		s.log.WithField("num", len(fragments.Users)).Debugf("fetched batch of users from Google Directory")
		for _, user := range fragments.Users {
			if _, allowed := allowedIDs[user.Id]; allowedIDs != nil && !allowed {
				continue
			}
			users = append(users, usersyncer.Profile{
				ExternalID: user.Id,
				Email:      strings.ToLower(user.PrimaryEmail),
				FullName:   user.Name.FullName,
				GivenName:  user.Name.GivenName,
				FamilyName: user.Name.FamilyName,
			})
		}
		return nil
	}

	s.log.Debugf("start fetching users from Google Directory")
	t := time.Now()
	err := s.service.Users.
		List().
		Domain(s.tenantDomain).
		ShowDeleted("false").
		Query("isSuspended=false").
		Pages(ctx, callback)
	s.log.WithFields(logrus.Fields{
		"duration":  time.Since(t),
		"num_users": len(users),
	}).Debugf("finished fetching users from Google Directory")
	if err != nil {
		return nil, err
	}
	return users, nil
}

func (s *Directory) AdminCandidate(ctx context.Context, id string, grant bool) (string, error) {
	u, err := s.service.Users.Get(id).Context(ctx).Do()
	if hasGoogleStatus(err, http.StatusNotFound) {
		return "", usersyncer.ErrInvalidAdminUser
	}
	if err != nil {
		return "", fmt.Errorf("look up user in Google Directory: %w", err)
	}
	if u.Id != id || !strings.HasSuffix(strings.ToLower(u.PrimaryEmail), "@"+strings.ToLower(s.tenantDomain)) {
		return "", usersyncer.ErrInvalidAdminUser
	}
	if grant && (u.Suspended || u.Archived) {
		return "", apierror.Errorf("Global admin access can only be granted to active users.")
	}
	if grant && s.userGroupPrefix != "" {
		membership, err := s.service.Members.HasMember(s.userGroupPrefix+"@"+s.tenantDomain, id).Context(ctx).Do()
		if err != nil {
			return "", fmt.Errorf("check membership in the user sync group: %w", err)
		}
		if !membership.IsMember {
			return "", apierror.Errorf("Global admin access can only be granted to members of the user sync group.")
		}
	}
	return u.PrimaryEmail, nil
}

func (s *Directory) UpdateAdminGroup(ctx context.Context, id, email string, admin bool) error {
	group := s.adminGroupEmail()
	if admin {
		_, err := s.service.Members.Insert(group, &admindirectoryv1.Member{
			Email: email,
			Role:  "MEMBER",
		}).Context(ctx).Do()
		if err != nil && !hasGoogleStatus(err, http.StatusConflict) {
			return fmt.Errorf("add member to the Google admin group: %w", err)
		}
	} else if err := s.service.Members.Delete(group, id).Context(ctx).Do(); err != nil && !hasGoogleStatus(err, http.StatusNotFound) {
		return fmt.Errorf("remove member from the Google admin group: %w", err)
	}

	return nil
}

func (s *Directory) adminGroupEmail() string {
	return s.adminGroupPrefix + "@" + s.tenantDomain
}

func hasGoogleStatus(err error, status int) bool {
	var googleError *googleapi.Error
	return errors.As(err, &googleError) && googleError.Code == status
}
