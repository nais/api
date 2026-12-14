package localdirectory

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nais/api/internal/user"
	"github.com/nais/api/internal/usersync/usersyncer"
	"github.com/nais/api/internal/usersync/usersyncsql"
)

type Directory string

const (
	naisCSV            = "import-zitadel-nais-users.csv"
	tenantExport       = "export-zitadel-tenant-users.csv"
	tenantUsersImport  = "import-google-users.csv"
	tenantAdminsImport = "import-google-admins.csv"
)

var (
	userHeader  = []string{"id", "name", "email"}
	adminHeader = []string{"id"}
)

type fileUser struct {
	ID, Name, Email string
}

func (dir Directory) readCSV(name string, header []string) ([][]string, error) {
	path := filepath.Join(string(dir), name)
	f, err := os.Open(path) // #nosec G304 -- the directory is local configuration and group names are constants.
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(rows) == 0 || !slices.Equal(rows[0], header) {
		return nil, fmt.Errorf("%s: expected header %s", path, strings.Join(header, ","))
	}
	return rows[1:], nil
}

func (d Directory) Users(context.Context) ([]usersyncer.Profile, error) {
	return d.profiles(tenantUsersImport)
}

func (d Directory) profiles(name string) ([]usersyncer.Profile, error) {
	rows, err := d.readCSV(name, userHeader)
	if err != nil {
		return nil, err
	}
	var users []usersyncer.Profile
	ids, emails := map[string]bool{}, map[string]bool{}
	for i, row := range rows {
		id := strings.TrimSpace(row[0])
		fullName := strings.TrimSpace(row[1])
		email := strings.ToLower(strings.TrimSpace(row[2]))
		if id == "" || fullName == "" || email == "" || ids[id] || emails[email] {
			return nil, fmt.Errorf("%s: record %d must have a name, unique ID and unique email", name, i+2)
		}
		ids[id], emails[email] = true, true
		given, family, _ := strings.Cut(fullName, " ")
		users = append(users, usersyncer.Profile{
			ExternalID: id,
			Email:      email,
			FullName:   fullName,
			GivenName:  given,
			FamilyName: family,
		})
	}
	return users, nil
}

func (d Directory) AdminIDs(context.Context) ([]string, error) {
	rows, err := d.readCSV(tenantAdminsImport, adminHeader)
	if err != nil {
		return nil, err
	}
	var ids []string
	for i, row := range rows {
		id := strings.TrimSpace(row[0])
		if id == "" {
			return nil, fmt.Errorf("%s: record %d has an empty member ID", tenantAdminsImport, i+2)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func (d Directory) AdminCandidate(ctx context.Context, id string, _ bool) (string, error) {
	users, err := d.Users(ctx)
	if err != nil {
		return "", err
	}
	for _, u := range users {
		if u.ExternalID == id {
			return u.Email, nil
		}
	}
	return "", usersyncer.ErrInvalidAdminUser
}

func (d Directory) UpdateAdminGroup(ctx context.Context, id, _ string, admin bool) error {
	ids, err := d.AdminIDs(ctx)
	if err != nil || slices.Contains(ids, id) == admin {
		return err
	}
	if admin {
		ids = append(ids, id)
	} else {
		ids = slices.DeleteFunc(ids, func(member string) bool { return member == id })
	}
	return writeAdmins(string(d), ids, true)
}

// SeedGroupFiles initializes the local directory from the actual database identities.
func SeedGroupFiles(dir string, users []*usersyncsql.User, replace bool) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	group := make([]fileUser, 0, len(users))
	admins := []string{}
	var naisUsers []fileUser
	for _, u := range users {
		profile := fileUser{ID: u.ExternalID, Name: u.Name, Email: u.Email}
		if u.Source != nil && *u.Source == string(user.UserSourceNais) {
			naisUsers = append(naisUsers, profile)
			continue
		}
		group = append(group, profile)
		if u.Admin {
			admins = append(admins, u.ExternalID)
		}
	}
	if err := writeUsers(dir, tenantUsersImport, group, replace); err != nil {
		return err
	}
	if err := writeAdmins(dir, admins, replace); err != nil {
		return err
	}
	if err := writeUsers(dir, naisCSV, naisUsers, replace); err != nil {
		return err
	}
	return writeUsers(dir, tenantExport, group, replace)
}

func writeAdmins(dir string, ids []string, replace bool) error {
	rows := [][]string{adminHeader}
	for _, id := range ids {
		rows = append(rows, []string{id})
	}
	return writeCSV(dir, tenantAdminsImport, rows, replace)
}

func writeUsers(dir, name string, users []fileUser, replace bool) error {
	rows := [][]string{userHeader}
	for _, u := range users {
		rows = append(rows, []string{u.ID, u.Name, u.Email})
	}
	return writeCSV(dir, name, rows, replace)
}

func writeCSV(dir, name string, rows [][]string, replace bool) error {
	f, err := os.CreateTemp(dir, name+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	err = csv.NewWriter(f).WriteAll(rows)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	path := filepath.Join(dir, name)
	if replace {
		return os.Rename(f.Name(), path)
	}
	if err := os.Link(f.Name(), path); !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

// Organization models the independent nais.io import and tenant export.
type Organization struct{ Dir Directory }

func (o Organization) Users(context.Context) ([]usersyncer.Profile, error) {
	return o.Dir.profiles(naisCSV)
}

func (o Organization) ExportTenantUsers(ctx context.Context, profiles []usersyncer.Profile) error {
	current, err := o.Dir.readCSV(tenantExport, userHeader)
	if err != nil {
		return err
	}
	rows := [][]string{userHeader}
	for _, u := range profiles {
		rows = append(rows, []string{u.ExternalID, u.FullName, u.Email})
	}
	if slices.EqualFunc(current, rows[1:], slices.Equal[[]string]) {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return writeCSV(string(o.Dir), tenantExport, rows, true)
}
