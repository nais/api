//go:build integration_test

package usersyncer_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/database"
	"github.com/nais/api/internal/graph/pagination"
	"github.com/nais/api/internal/test"
	"github.com/nais/api/internal/user"
	"github.com/nais/api/internal/usersync"
	"github.com/nais/api/internal/usersync/googledirectory"
	"github.com/nais/api/internal/usersync/localdirectory"
	"github.com/nais/api/internal/usersync/usersyncer"
	"github.com/nais/api/internal/usersync/usersyncsql"
	"github.com/sirupsen/logrus"
	logrustest "github.com/sirupsen/logrus/hooks/test"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	admindirectoryv1 "google.golang.org/api/admin/directory/v1"
	"google.golang.org/api/option"
	"k8s.io/utils/ptr"
)

const (
	domain           = "example.com"
	adminGroupPrefix = "console-admins"
)

func TestSync(t *testing.T) {
	ctx := context.Background()
	log, _ := logrustest.NewNullLogger()

	container, dsn, err := startPostgresql(ctx, t, log)
	if err != nil {
		t.Fatalf("failed to start postgres container: %v", err)
	}

	setup := func(t *testing.T) (context.Context, *pgxpool.Pool) {
		pool := getConnection(ctx, t, container, dsn, log)
		ctx = database.NewLoaderContext(ctx, pool)
		ctx = user.NewLoaderContext(ctx, pool)
		return ctx, pool
	}
	t.Run("local group edits and admin mutations survive subsequent syncs", func(t *testing.T) {
		ctx, pool := setup(t)
		dir := t.TempDir()
		members := []*usersyncsql.User{{ExternalID: "dev", Name: "Dev Usersen", Email: "dev@example.com"}}
		if err := localdirectory.SeedGroupFiles(dir, members, true); err != nil {
			t.Fatal(err)
		}
		directory := localdirectory.Directory(dir)
		org := localdirectory.Organization{Dir: directory}
		s, err := usersyncer.New(pool, domain, directory, org, org, log)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		dev, err := user.GetByEmail(ctx, "dev@example.com")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetAdmin(ctx, "operator@example.com", dev, true); err != nil {
			t.Fatal(err)
		}
		if err := localdirectory.SeedGroupFiles(dir, members, false); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		q := usersyncsql.New(pool)
		admins, err := q.ListGlobalAdmins(ctx)
		if err != nil || len(admins) != 1 || admins[0].ID != dev.UUID {
			t.Fatalf("expected dev to remain admin after sync, got %v, %v", admins, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "import-google-users.csv"), []byte("id,name,email\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(dir, "import-google-admins.csv")); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Sync(ctx); err == nil {
			t.Fatal("sync with missing admin file succeeded")
		}
		if users, err := q.List(ctx); err != nil || len(users) != 1 {
			t.Fatalf("failed sync did not preserve user: %v, %v", users, err)
		}
		if err := localdirectory.SeedGroupFiles(dir, members, false); err != nil {
			t.Fatal(err)
		}
		if result, err := s.Sync(ctx); err != nil || result.Changes.Deleted != 1 {
			t.Fatalf("expected removal from import-google-users.csv to delete dev, got %+v, %v", result, err)
		}
	})

	t.Run("local Zitadel import and export", func(t *testing.T) {
		ctx, pool := setup(t)
		dir := t.TempDir()
		members := []*usersyncsql.User{
			{ExternalID: "dev", Name: "Dev Usersen", Email: "dev@example.com"},
			{ExternalID: "admin", Name: "Admin Usersen", Email: "admin@example.com", Admin: true},
		}
		if err := localdirectory.SeedGroupFiles(dir, members, true); err != nil {
			t.Fatal(err)
		}
		directory := localdirectory.Directory(dir)
		org := localdirectory.Organization{Dir: directory}
		s, err := usersyncer.New(pool, domain, directory, org, org, log)
		if err != nil {
			t.Fatal(err)
		}
		csv := filepath.Join(dir, "import-zitadel-nais-users.csv")
		export := filepath.Join(dir, "export-zitadel-tenant-users.csv")
		write := func(path, contents string) {
			t.Helper()
			if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		const header = "id,name,email\n"
		write(csv, header+`nais-1,"Doe, Jane",jane@nais.io`)
		// Exercise update, create and delete in the tenant organization in a single sync.
		write(export, header+"dev,Old,old@example.com\ndeparted,Departed,gone@example.com\n")
		if _, err := s.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		viewer, err := user.GetByEmail(ctx, "jane@nais.io")
		if err != nil || viewer.Name != "Doe, Jane" || viewer.Source == nil || *viewer.Source != user.UserSourceNais {
			t.Fatalf("expected a NAIS user from the quoted CSV record, got %+v, %v", viewer, err)
		}
		data, err := os.ReadFile(export)
		if err != nil {
			t.Fatal(err)
		}
		want := header + "dev,Dev Usersen,dev@example.com\nadmin,Admin Usersen,admin@example.com\n"
		if diff := cmp.Diff(want, string(data)); diff != "" {
			t.Fatalf("tenant export (-want +got):\n%s", diff)
		}
		write(csv, header+"broken,record")
		if _, err := s.Sync(ctx); err == nil {
			t.Fatal("sync accepted an incomplete CSV record")
		}
		write(csv, header)
		if result, err := s.Sync(ctx); err != nil || result.Changes != (usersyncer.UserChanges{Deleted: 1}) {
			t.Fatalf("expected only the removed CSV user to be deleted, got %+v, %v", result, err)
		}
	})

	t.Run("No local users, no remote users", func(t *testing.T) {
		ctx, pool := setup(t)

		httpClient := test.NewTestHttpClient(
			func(req *http.Request) *http.Response {
				return test.Response("200 OK", `{"users":[]}`)
			},
			func(req *http.Request) *http.Response {
				return test.Response("200 OK", `{"members":[]}`)
			},
		)

		svc, err := admindirectoryv1.NewService(ctx, option.WithHTTPClient(httpClient))
		if err != nil {
			t.Fatal(err)
		}

		// TODO: Add tests for Zitadel API operations
		_, err = newTestSyncer(t, pool, googledirectory.New(svc, domain, adminGroupPrefix, "", log), nil, nil, log).
			Sync(ctx)
		if err != nil {
			t.Fatal(err)
		}

		p, _ := pagination.ParsePage(nil, nil, nil, nil)
		if users, err := user.List(ctx, p, nil, nil); err != nil {
			t.Fatal(err)
		} else if total := len(users.Nodes()); total != 0 {
			t.Fatalf("expected 0 users, got %d", total)
		}
	})

	t.Run("Local users, no remote users", func(t *testing.T) {
		ctx, pool := setup(t)
		querier := usersyncsql.New(pool)

		user1, err := querier.Create(ctx, usersyncsql.CreateParams{
			Name:       "User 1",
			Email:      "user1@example.com",
			ExternalID: "123",
		})
		if err != nil {
			t.Fatal(err)
		}

		user2, err := querier.Create(ctx, usersyncsql.CreateParams{
			Name:       "User 2",
			Email:      "user2@example.com",
			ExternalID: "456",
		})
		if err != nil {
			t.Fatal(err)
		}

		if err := querier.AssignGlobalRole(ctx, usersyncsql.AssignGlobalRoleParams{
			UserID:   user1.ID,
			RoleName: "Team creator",
		}); err != nil {
			t.Fatal(err)
		}

		if err := querier.AssignGlobalAdmin(ctx, user2.ID); err != nil {
			t.Fatal(err)
		}

		httpClient := test.NewTestHttpClient(
			func(req *http.Request) *http.Response {
				return test.Response("200 OK", `{"users":[]}`)
			},
			func(req *http.Request) *http.Response {
				return test.Response("200 OK", `{"members":[]}`)
			},
		)
		svc, err := admindirectoryv1.NewService(ctx, option.WithHTTPClient(httpClient))
		if err != nil {
			t.Fatal(err)
		}

		_, err = newTestSyncer(t, pool, googledirectory.New(svc, domain, adminGroupPrefix, "", log), nil, nil, log).
			Sync(ctx)
		if err != nil {
			t.Fatal(err)
		}

		p, _ := pagination.ParsePage(nil, nil, nil, nil)
		if users, err := user.List(ctx, p, nil, nil); err != nil {
			t.Fatal(err)
		} else if total := len(users.Nodes()); total != 0 {
			t.Fatalf("expected 0 users, got %d", total)
		}
	})

	t.Run("Without a user group, sync keeps eligible users and removes departed users", func(t *testing.T) {
		ctx, pool := setup(t)
		querier := usersyncsql.New(pool)

		userWithIncorrectName, err := querier.Create(ctx, usersyncsql.CreateParams{
			Name:       "Incorrect Name",
			Email:      "user1@example.com",
			ExternalID: "1",
		})
		if err != nil {
			t.Fatal(err)
		}

		userWithIncorrectEmail, err := querier.Create(ctx, usersyncsql.CreateParams{
			Name:       "Some Name",
			Email:      "incorrect@example.com",
			ExternalID: "2",
		})
		if err != nil {
			t.Fatal(err)
		}

		userThatWillBeDeleted, err := querier.Create(ctx, usersyncsql.CreateParams{
			Name:       "Delete Me",
			Email:      "delete-me@example.com",
			ExternalID: "3",
		})
		if err != nil {
			t.Fatal(err)
		}

		userThatShouldLoseAdminRole, err := querier.Create(ctx, usersyncsql.CreateParams{
			Name:       "Should Lose Admin",
			Email:      "should-lose-admin@example.com",
			ExternalID: "4",
		})
		if err != nil {
			t.Fatal(err)
		}

		if err := querier.AssignGlobalAdmin(ctx, userThatShouldLoseAdminRole.ID); err != nil {
			t.Fatal(err)
		}

		httpClient := test.NewTestHttpClient(
			func(req *http.Request) *http.Response {
				if req.URL.Path != "/admin/directory/v1/users" {
					t.Errorf("expected a directory user listing without a user group lookup, got %s", req.URL)
				}
				return test.Response("200 OK", `{"users":[`+
					`{"id": "1", "primaryEmail":"user1@example.com","name":{"fullName":"Correct Name"}},`+ // Kept and updated despite not belonging to any group
					`{"id": "2", "primaryEmail":"user2@example.com","name":{"fullName":"Some Name"}},`+ // Will update email of local user
					`{"id": "4", "primaryEmail":"should-lose-admin@example.com","name":{"fullName":"Should Lose Admin"}},`+ // Will lose admin role
					`{"id": "5", "primaryEmail":"create-me@example.com","name":{"fullName":"Create Me"}}]}`) // Will be created
			},
			func(req *http.Request) *http.Response {
				if want := "/admin/directory/v1/groups/" + adminGroupPrefix + "@" + domain + "/members"; req.URL.Path != want {
					t.Errorf("expected only the admin group to be looked up at %s, got %s", want, req.URL)
				}
				return test.Response("200 OK", `{"members":[`+
					`{"id": "2", "email":"user2@example.com", "status": "ACTIVE", "type": "USER"},`+ // Will be granted admin role
					`{"Id": "6", "email":"some-group@example.com", "type": "GROUP"},`+ // Group type, will be ignored
					`{"Id": "7", "email":"unknown-admin@example.com", "status": "ACTIVE", "type": "USER"},`+ // Unknown user, will be logged
					`{"Id": "8", "email":"inactive-user@example.com", "status":"SUSPENDED", "type": "USER"}]}`) // Invalid status, will be ignored
			},
		)
		svc, err := admindirectoryv1.NewService(ctx, option.WithHTTPClient(httpClient))
		if err != nil {
			t.Fatal(err)
		}

		result, err := newTestSyncer(t, pool, googledirectory.New(svc, domain, adminGroupPrefix, "", log), nil, nil, log).
			Sync(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// The user with an unchanged profile is still updated to record its source.
		if want := (usersyncer.UserChanges{Created: 1, Updated: 3, Deleted: 1, AdminGrants: 1, AdminRevocations: 1}); result.Changes != want {
			t.Errorf("committed user changes: got %+v, want %+v", result.Changes, want)
		}

		p, _ := pagination.ParsePage(nil, nil, nil, nil)
		if users, err := user.List(ctx, p, nil, nil); err != nil {
			t.Fatal(err)
		} else if total := len(users.Nodes()); total != 4 {
			t.Fatalf("expected 4 users, got %d", total)
		}

		entries, err := activitylog.ListForTenant(activitylog.NewLoaderContext(ctx, pool), p, &activitylog.TenantActivityLogFilter{
			ActivityLogFilter: activitylog.ActivityLogFilter{ResourceTypes: []activitylog.ActivityLogEntryResourceType{"USER_SYNC"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		counts := map[reflect.Type]int{}
		externalIDs := map[string]string{}
		for _, node := range entries.Nodes() {
			counts[reflect.TypeOf(node)]++
			switch entry := node.(type) {
			case usersync.UserSyncUserCreatedActivityLogEntry:
				externalIDs[entry.ResourceName] = ptr.Deref(entry.Data.ExternalID, "")
			case usersync.UserSyncUserUpdatedActivityLogEntry:
				externalIDs[entry.ResourceName] = ptr.Deref(entry.Data.ExternalID, "")
			}
		}
		wantCounts := map[reflect.Type]int{
			reflect.TypeFor[usersync.UserSyncUserCreatedActivityLogEntry]():  1,
			reflect.TypeFor[usersync.UserSyncUserUpdatedActivityLogEntry]():  2,
			reflect.TypeFor[usersync.UserSyncUserDeletedActivityLogEntry]():  1,
			reflect.TypeFor[usersync.UserSyncAdminGrantedActivityLogEntry](): 1,
			reflect.TypeFor[usersync.UserSyncAdminRevokedActivityLogEntry](): 1,
		}
		if diff := cmp.Diff(wantCounts, counts); diff != "" {
			t.Errorf("user sync activity counts (-want +got):\n%s", diff)
		}
		wantExternalIDs := map[string]string{"create-me@example.com": "5", "user1@example.com": "1", "user2@example.com": "2"}
		if diff := cmp.Diff(wantExternalIDs, externalIDs); diff != "" {
			t.Errorf("user sync activity external IDs (-want +got):\n%s", diff)
		}

		if u, err := user.Get(ctx, userWithIncorrectName.ID); err != nil {
			t.Fatal(err)
		} else if correctName := "Correct Name"; u.Name != correctName {
			t.Fatalf("expected name to be %q, got %q", correctName, u.Name)
		}

		if u, err := user.Get(ctx, userWithIncorrectEmail.ID); err != nil {
			t.Fatal(err)
		} else if correctEmail := "user2@example.com"; u.Email != correctEmail {
			t.Fatalf("expected email to be %q, got %q", correctEmail, u.Email)
		}

		if u, err := user.Get(ctx, userThatWillBeDeleted.ID); err == nil {
			t.Fatalf("expected user to be deleted, got %v", u)
		}

		if u, err := user.GetByEmail(ctx, "create-me@example.com"); err != nil {
			t.Fatal(err)
		} else if correctName := "Create Me"; u.Name != correctName {
			t.Fatalf("expected name to be %q, got %q", correctName, u.Name)
		}

		updatedUserThatShouldLoseAdmin, err := user.Get(ctx, userThatShouldLoseAdminRole.ID)
		if err != nil {
			t.Fatal(err)
		}
		if updatedUserThatShouldLoseAdmin.Admin {
			t.Fatalf("expected user to lose admin role, but still has it")
		}

		updatedUserWithIncorrectEmail, err := user.Get(ctx, userWithIncorrectEmail.ID)
		if err != nil {
			t.Fatal(err)
		}

		if !updatedUserWithIncorrectEmail.Admin {
			t.Fatalf("expected user to be granted admin role, but doesn't have it")
		}
	})

	t.Run("Direct admin membership changes update the local flag and record activity", func(t *testing.T) {
		ctx, pool := setup(t)
		const actor = "operator@example.com"
		const profile = `{"id":"123","primaryEmail":"current@example.com","name":{"fullName":"Target"}}`
		_, err := usersyncsql.New(pool).Create(ctx, usersyncsql.CreateParams{
			Name: "Target", Email: "old@example.com", ExternalID: "123",
		})
		if err != nil {
			t.Fatal(err)
		}

		target, err := user.GetByEmail(ctx, "old@example.com")
		if err != nil {
			t.Fatal(err)
		}
		const usersPath = "/admin/directory/v1/users"
		const membersPath = "/admin/directory/v1/groups/" + adminGroupPrefix + "@" + domain + "/members"
		checkRequest := func(method, path, status, body string) test.RoundTripFunc {
			return func(req *http.Request) *http.Response {
				if req.Method != method || req.URL.Path != path {
					t.Errorf("got %s %s, want %s %s", req.Method, req.URL.Path, method, path)
				}
				if method == http.MethodPost {
					var member admindirectoryv1.Member
					if err := json.NewDecoder(req.Body).Decode(&member); err != nil {
						t.Error(err)
					} else if member.Email != "current@example.com" || member.Role != "MEMBER" {
						t.Errorf("unexpected inserted member: %+v", member)
					}
				}
				return test.Response(status, body)
			}
		}

		for _, tc := range []struct {
			admin                bool
			method, path, status string
			body                 string
			wantError            bool
			wantAdmin            bool
		}{
			{true, http.MethodPost, membersPath, "200 OK", `{}`, false, true},
			{true, http.MethodPost, membersPath, "409 Conflict", `{"error":{"code":409}}`, false, true},
			{false, http.MethodDelete, membersPath + "/123", "403 Forbidden", `{"error":{"code":403}}`, true, true},
			{false, http.MethodDelete, membersPath + "/123", "204 No Content", "", false, false},
			{false, http.MethodDelete, membersPath + "/123", "404 Not Found", `{"error":{"code":404}}`, false, false},
		} {
			httpClient := test.NewTestHttpClient(
				checkRequest(http.MethodGet, usersPath+"/123", "200 OK", profile),
				checkRequest(tc.method, tc.path, tc.status, tc.body),
			)
			svc, err := admindirectoryv1.NewService(ctx, option.WithHTTPClient(httpClient))
			if err != nil {
				t.Fatal(err)
			}
			if err := newTestSyncer(t, pool, googledirectory.New(svc, domain, adminGroupPrefix, "", log), nil, nil, log).SetAdmin(ctx, actor, target, tc.admin); (err != nil) != tc.wantError {
				t.Fatalf("after %s (%s): got error %v, want error: %t", tc.method, tc.status, err, tc.wantError)
			}
			u, err := user.GetByExternalID(ctx, target.ExternalID)
			if err != nil {
				t.Fatal(err)
			}
			if u.Email != target.Email || u.IsAdmin() != tc.wantAdmin {
				t.Errorf("after %s (%s): got %s with isAdmin=%t, want %s with isAdmin=%t", tc.method, tc.status, u.Email, u.IsAdmin(), target.Email, tc.wantAdmin)
			}
		}

		page, _ := pagination.ParsePage(nil, nil, nil, nil)
		entries, err := activitylog.ListForTenant(activitylog.NewLoaderContext(ctx, pool), page, &activitylog.TenantActivityLogFilter{
			ActivityLogFilter: activitylog.ActivityLogFilter{ResourceTypes: []activitylog.ActivityLogEntryResourceType{"USER_SYNC"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		var got []activitylog.ActivityLogActivityType
		for _, node := range entries.Nodes() {
			var entryActor, resourceName string
			switch entry := node.(type) {
			case usersync.UserSyncAdminGrantedActivityLogEntry:
				entryActor, resourceName = entry.Actor, entry.ResourceName
				got = append(got, entry.ActivityType)
			case usersync.UserSyncAdminRevokedActivityLogEntry:
				entryActor, resourceName = entry.Actor, entry.ResourceName
				got = append(got, entry.ActivityType)
			default:
				t.Fatalf("unexpected activity log entry type %T", node)
			}
			if entryActor != actor || resourceName != target.Email {
				t.Errorf("unexpected actor or target on %T: actor %q, resource name %q", node, entryActor, resourceName)
			}
		}
		want := []activitylog.ActivityLogActivityType{"USER_SYNC_ADMIN_REVOKED", "USER_SYNC_ADMIN_GRANTED"}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("admin activity entries (-want +got):\n%s", diff)
		}
	})

	t.Run("Only members of the configured user group are synced", func(t *testing.T) {
		ctx, pool := setup(t)
		removed, err := usersyncsql.New(pool).Create(ctx, usersyncsql.CreateParams{
			Name:       "Removed User",
			Email:      "removed@example.com",
			ExternalID: "2",
		})
		if err != nil {
			t.Fatal(err)
		}

		httpClient := test.NewTestHttpClient(
			func(req *http.Request) *http.Response {
				return test.Response("200 OK", `{"members":[{"id":"1","status":"ACTIVE","type":"USER"}]}`)
			},
			func(req *http.Request) *http.Response {
				return test.Response("200 OK", `{"users":[
					{"id":"1","primaryEmail":"admin@example.com","name":{"fullName":"Admin"}},
					{"id":"2","primaryEmail":"removed@example.com","name":{"fullName":"Removed User"}},
					{"id":"3","primaryEmail":"excluded@example.com","name":{"fullName":"Excluded User"}}
				]}`)
			},
			func(req *http.Request) *http.Response {
				return test.Response("200 OK", `{"members":[
					{"id":"1","status":"ACTIVE","type":"USER"},
					{"id":"2","status":"ACTIVE","type":"USER"},
					{"id":"3","status":"ACTIVE","type":"USER"}
				]}`)
			},
		)
		svc, err := admindirectoryv1.NewService(ctx, option.WithHTTPClient(httpClient))
		if err != nil {
			t.Fatal(err)
		}
		result, err := newTestSyncer(t, pool, googledirectory.New(svc, domain, adminGroupPrefix, "console-users", log), nil, nil, log).Sync(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if result.TenantUsers == nil || *result.TenantUsers != 1 || result.NaisUsers != nil {
			t.Errorf("expected only one eligible Google user in the snapshot, got %+v", result)
		}

		p, _ := pagination.ParsePage(nil, nil, nil, nil)
		users, err := user.List(ctx, p, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		nodes := users.Nodes()
		if len(nodes) != 1 || nodes[0].Email != "admin@example.com" || !nodes[0].Admin {
			t.Fatalf("expected only the user in both groups to be synced and granted admin, got %v", nodes)
		}
		if u, err := user.Get(ctx, removed.ID); err == nil {
			t.Fatalf("expected removed user to be deleted, got %v", u)
		}
	})

	t.Run("failed Google users page preserves existing users and skips export", func(t *testing.T) {
		ctx, pool := setup(t)
		q := usersyncsql.New(pool)
		keep, err := q.Create(ctx, usersyncsql.CreateParams{Name: "Keep", Email: "keep@example.com", ExternalID: "keep"})
		if err != nil {
			t.Fatal(err)
		}
		client := test.NewTestHttpClient(
			func(*http.Request) *http.Response {
				return test.Response("200 OK", `{"nextPageToken":"next","users":[{"id":"new","primaryEmail":"new@example.com","name":{"fullName":"New"}}]}`)
			},
			func(req *http.Request) *http.Response {
				if req.URL.Query().Get("pageToken") != "next" {
					t.Errorf("unexpected page request: %s", req.URL)
				}
				return test.Response("403 Forbidden", `{"error":{"code":403}}`)
			},
		)
		svc, err := admindirectoryv1.NewService(ctx, option.WithHTTPClient(client))
		if err != nil {
			t.Fatal(err)
		}
		s := newTestSyncer(t, pool, googledirectory.New(svc, domain, adminGroupPrefix, "", log), nil, unexpectedExport{t}, log)
		if result, err := s.Sync(ctx); err == nil || result != (usersyncer.SyncResult{}) {
			t.Fatalf("expected a failed snapshot, got %+v, %v", result, err)
		}
		rows, err := q.List(ctx)
		if err != nil || len(rows) != 1 || rows[0].ID != keep.ID {
			t.Fatalf("partial Google snapshot changed the database: %v, %v", rows, err)
		}
	})

	t.Run("Rolled back deletions are not reported as committed changes", func(t *testing.T) {
		ctx, pool := setup(t)
		q := usersyncsql.New(pool)
		existing, err := q.Create(ctx, usersyncsql.CreateParams{
			Name: "Existing User", Email: "existing@example.com", ExternalID: "1",
		})
		if err != nil {
			t.Fatal(err)
		}
		httpClient := test.NewTestHttpClient(
			func(*http.Request) *http.Response { return test.Response("200 OK", `{"users":[]}`) },
			func(*http.Request) *http.Response { return test.Response("403 Forbidden", `{"error":{"code":403}}`) },
		)
		svc, err := admindirectoryv1.NewService(ctx, option.WithHTTPClient(httpClient))
		if err != nil {
			t.Fatal(err)
		}
		result, err := newTestSyncer(t, pool, googledirectory.New(svc, domain, adminGroupPrefix, "", log), nil, nil, log).Sync(ctx)
		if err == nil {
			t.Fatal("expected sync to fail when the admin group lookup fails")
		}
		if result.Changes != (usersyncer.UserChanges{}) {
			t.Errorf("expected no committed changes, got %+v", result.Changes)
		}
		if _, err := user.Get(ctx, existing.ID); err != nil {
			t.Fatalf("expected the deletion to be rolled back: %v", err)
		}
	})
}

func startPostgresql(ctx context.Context, t *testing.T, log logrus.FieldLogger) (container *postgres.PostgresContainer, dsn string, err error) {
	container, err = postgres.Run(
		ctx,
		"docker.io/postgres:16-alpine",
		postgres.WithDatabase("test"),
		postgres.WithUsername("test"),
		postgres.WithPassword("test"),
		postgres.WithSQLDriver("pgx"),
		postgres.BasicWaitStrategies(),
	)
	defer testcontainers.CleanupContainer(t, container)

	if err != nil {
		return nil, "", fmt.Errorf("failed to start container: %w", err)
	}

	dsn, err = container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		return nil, "", fmt.Errorf("failed to get connection string: %w", err)
	}

	pool, err := database.NewPool(ctx, dsn, log, true)
	if err != nil {
		return nil, "", fmt.Errorf("failed to create pool: %w", err)
	}
	pool.Close()

	if err := container.Snapshot(ctx); err != nil {
		return nil, "", fmt.Errorf("failed to snapshot: %w", err)
	}

	return container, dsn, nil
}

func getConnection(ctx context.Context, t *testing.T, container *postgres.PostgresContainer, dsn string, log logrus.FieldLogger) *pgxpool.Pool {
	pool, _ := database.NewPool(ctx, dsn, log, false)

	t.Cleanup(func() {
		pool.Close()
		if err := container.Restore(ctx); err != nil {
			t.Fatalf("failed to restore database: %v", err)
		}
	})

	return pool
}

func newTestSyncer(t *testing.T, pool *pgxpool.Pool, tenant usersyncer.TenantDirectory, nais usersyncer.UserSource, export usersyncer.TenantExporter, log logrus.FieldLogger) *usersyncer.Usersynchronizer {
	t.Helper()
	s, err := usersyncer.New(pool, domain, tenant, nais, export, log)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
