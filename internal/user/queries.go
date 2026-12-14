package user

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/user/usersql"
)

func Get(ctx context.Context, userID uuid.UUID) (*User, error) {
	user, err := fromContext(ctx).userLoader.Load(ctx, userID)
	if err != nil {
		return nil, handleError(err)
	}
	return user, nil
}

func GetByIdent(ctx context.Context, ident ident.Ident) (*User, error) {
	uid, err := parseIdent(ident)
	if err != nil {
		return nil, err
	}
	return Get(ctx, uid)
}

func List(ctx context.Context, page *pagination.Pagination, orderBy *UserOrder, filter *UserFilter) (*UserConnection, error) {
	sources, isAdmin, query := filter.queryFilters()
	ret, err := db(ctx).List(ctx, usersql.ListParams{
		Offset:  page.Offset(),
		Limit:   page.Limit(),
		OrderBy: orderBy.String(),
		Sources: sources,
		IsAdmin: isAdmin,
		Query:   query,
	})
	if err != nil {
		return nil, err
	}

	total := 0
	if len(ret) > 0 {
		total = int(ret[0].TotalCount)
	}
	conn := pagination.NewConvertConnection(ret, page, total, func(from *usersql.ListRow) *User {
		return toGraphUser(&from.User)
	})
	return &UserConnection{Connection: *conn, filter: filter}, nil
}

func (f *UserFilter) queryFilters() (sources []string, isAdmin *bool, query string) {
	if f == nil {
		return nil, nil, ""
	}
	if f.Sources != nil {
		sources = make([]string, len(f.Sources))
		for i, source := range f.Sources {
			sources[i] = string(source)
		}
	}
	if f.Query != nil {
		query = strings.TrimSpace(*f.Query)
	}
	return sources, f.IsAdmin, query
}

func GetByEmail(ctx context.Context, email string) (*User, error) {
	u, err := db(ctx).GetByEmail(ctx, email)
	if err != nil {
		return nil, handleError(err)
	}
	return toGraphUser(u), nil
}

func ListGCPGroupsForUser(ctx context.Context, userID uuid.UUID) ([]string, error) {
	return db(ctx).ListGCPGroupsForUser(ctx, userID)
}

func GetByExternalID(ctx context.Context, externalID string) (*User, error) {
	u, err := db(ctx).GetByExternalID(ctx, externalID)
	if err != nil {
		return nil, handleError(err)
	}
	return toGraphUser(u), nil
}
