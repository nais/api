package authz

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/nais/api/internal/auth/authz/authzsql"
	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/slug"
	"k8s.io/utils/ptr"
)

const gitHubRepositoryRole = "GitHub repository"

func ListRoles(ctx context.Context, page *pagination.Pagination, filter *RoleFilter) (*RoleConnection, error) {
	q := db(ctx)

	if filter == nil {
		filter = &RoleFilter{}
	}

	ret, err := q.ListRoles(ctx, authzsql.ListRolesParams{
		Offset:        page.Offset(),
		Limit:         page.Limit(),
		ExcludeGlobal: ptr.Deref(filter.ExcludeGlobalRoles, false),
	})
	if err != nil {
		return nil, err
	}

	total, err := q.CountRoles(ctx)
	if err != nil {
		return nil, err
	}
	return pagination.NewConvertConnection(ret, page, total, toGraphRole), nil
}

func ListRolesForServiceAccount(ctx context.Context, serviceAccountID uuid.UUID, page *pagination.Pagination) (*RoleConnection, error) {
	q := db(ctx)

	ret, err := q.ListRolesForServiceAccount(ctx, authzsql.ListRolesForServiceAccountParams{
		Offset:           page.Offset(),
		Limit:            page.Limit(),
		ServiceAccountID: serviceAccountID,
	})
	if err != nil {
		return nil, err
	}

	total, err := q.CountRolesForServiceAccount(ctx, serviceAccountID)
	if err != nil {
		return nil, err
	}
	return pagination.NewConvertConnection(ret, page, total, toGraphRole), nil
}

func getRoleByIdent(ctx context.Context, id ident.Ident) (*Role, error) {
	name, err := parseRoleIdent(id)
	if err != nil {
		return nil, err
	}

	row, err := db(ctx).GetRoleByName(ctx, name)
	if err != nil {
		return nil, err
	}

	return toGraphRole(row), nil
}

func ForUser(ctx context.Context, userID uuid.UUID) ([]*Role, error) {
	ur, err := fromContext(ctx).userRoles.Load(ctx, userID)
	if err != nil && errors.Is(err, pgx.ErrNoRows) {
		return []*Role{}, nil
	} else if err != nil {
		return nil, err
	}
	return ur.Roles, nil
}

func ForServiceAccount(ctx context.Context, serviceAccountID uuid.UUID) ([]*Role, error) {
	sar, err := fromContext(ctx).serviceAccountRoles.Load(ctx, serviceAccountID)
	if err != nil && errors.Is(err, pgx.ErrNoRows) {
		return []*Role{}, nil
	} else if err != nil {
		return nil, err
	}
	return sar.Roles, nil
}

func AssignRoleToServiceAccount(ctx context.Context, serviceAccountID uuid.UUID, roleName string) error {
	if roleName == gitHubRepositoryRole {
		return apierror.Errorf("The GitHub repository role is assigned through repository links.")
	}
	return db(ctx).AssignRoleToServiceAccount(ctx, authzsql.AssignRoleToServiceAccountParams{
		ServiceAccountID: serviceAccountID,
		RoleName:         roleName,
	})
}

func RevokeRoleFromServiceAccount(ctx context.Context, serviceAccountID uuid.UUID, roleName string) error {
	return db(ctx).RevokeRoleFromServiceAccount(ctx, authzsql.RevokeRoleFromServiceAccountParams{
		ServiceAccountID: serviceAccountID,
		RoleName:         roleName,
	})
}

func MakeUserTeamMember(ctx context.Context, userID uuid.UUID, teamSlug slug.Slug) error {
	return db(ctx).AssignTeamRoleToUser(ctx, authzsql.AssignTeamRoleToUserParams{
		UserID:         userID,
		RoleName:       "Team member",
		TargetTeamSlug: teamSlug,
	})
}

func MakeUserTeamOwner(ctx context.Context, userID uuid.UUID, teamSlug slug.Slug) error {
	return db(ctx).AssignTeamRoleToUser(ctx, authzsql.AssignTeamRoleToUserParams{
		UserID:         userID,
		RoleName:       "Team owner",
		TargetTeamSlug: teamSlug,
	})
}

func GetRole(ctx context.Context, name string) (*Role, error) {
	row, err := db(ctx).GetRoleByName(ctx, name)
	if err != nil {
		return nil, err
	}

	return toGraphRole(row), nil
}

func ServiceAccountHasRole(ctx context.Context, serviceAccountID uuid.UUID, roleName string) (bool, error) {
	return db(ctx).ServiceAccountHasRole(ctx, authzsql.ServiceAccountHasRoleParams{
		ServiceAccountID: serviceAccountID,
		RoleName:         roleName,
	})
}
