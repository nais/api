//go:build integration_test

package graph_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/activitylog/webhook"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/database"
	"github.com/nais/api/internal/deployment"
	"github.com/nais/api/internal/graph"
	"github.com/nais/api/internal/graph/gengql"
	"github.com/nais/api/internal/graph/ident"
	"github.com/nais/api/internal/kubernetes"
	"github.com/nais/api/internal/kubernetes/fake"
	"github.com/nais/api/internal/kubernetes/watcher"
	"github.com/nais/api/internal/persistence/opensearch"
	naisp "github.com/nais/api/internal/persistence/postgres"
	"github.com/nais/api/internal/persistence/valkey"
	"github.com/nais/api/internal/serviceaccount"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/team"
	hookdfake "github.com/nais/api/internal/thirdparty/hookd/fake"
	"github.com/nais/api/internal/user"
	"github.com/nais/api/internal/usersync"
	"github.com/nais/api/internal/workload/application"
	"github.com/nais/api/internal/workload/config"
	"github.com/nais/api/internal/workload/secret"
	"github.com/pressly/goose/v3"
	"github.com/sirupsen/logrus"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"google.golang.org/protobuf/reflect/protoreflect"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
)

type preflightTestTopic struct{}

func (preflightTestTopic) String() string { return "test-topic" }

func (preflightTestTopic) Publish(context.Context, protoreflect.ProtoMessage, map[string]string) (string, error) {
	return "test-message", nil
}

func setupPreflightTestDB(t *testing.T) (context.Context, *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()

	dsn := os.Getenv("IAM_TEST_DATABASE_DSN")
	if dsn == "" {
		container, err := postgres.Run(ctx, "docker.io/postgres:16-alpine",
			postgres.WithDatabase("preflight_test"),
			postgres.WithUsername("test"),
			postgres.WithPassword("test"),
			postgres.BasicWaitStrategies(),
		)
		if err != nil {
			t.Fatalf("start postgres: %v", err)
		}
		t.Cleanup(func() { _ = container.Terminate(context.Background()) })
		dsn, err = container.ConnectionString(ctx, "sslmode=disable")
		if err != nil {
			t.Fatalf("dsn: %v", err)
		}
	} else {
		sqlClean, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = sqlClean.ExecContext(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`)
		_ = sqlClean.Close()
	}

	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	log := logrus.New()
	log.SetOutput(io.Discard)
	goose.SetLogger(log)
	goose.SetBaseFS(os.DirFS(filepath.Join("..", "database")))
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpContext(ctx, sqlDB, "migrations"); err != nil {
		t.Fatalf("goose up: %v", err)
	}

	pool, err := database.NewPool(ctx, dsn, log, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	return ctx, pool
}

func TestViewerAccessPreflightBatchHiddenTargetsAndExpiryRace(t *testing.T) {
	baseCtx, pool := setupPreflightTestDB(t)

	log := logrus.New()
	log.SetOutput(io.Discard)

	payments := slug.Slug("payments")
	if _, err := pool.Exec(baseCtx, `INSERT INTO teams (slug, purpose, slack_channel) VALUES ('payments', 'payments team', '#payments'), ('vault-team', 'vault team', '#vault')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(baseCtx, `INSERT INTO environments (name) VALUES ('dev'), ('prod'), ('unsupported')`); err != nil {
		t.Fatal(err)
	}

	var tadminID, devUserID uuid.UUID
	if err := pool.QueryRow(baseCtx, `INSERT INTO users (name, email, external_id) VALUES ('Admin', 'tadmin@example.com', 'ext-a') RETURNING id`).Scan(&tadminID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(baseCtx, `INSERT INTO users (name, email, external_id) VALUES ('Dev', 'dev@example.com', 'ext-d') RETURNING id`).Scan(&devUserID); err != nil {
		t.Fatal(err)
	}

	// Seed a private webhook subscription in secretTeam (hidden from dev@example.com).
	var realWebhookUUID uuid.UUID
	if err := pool.QueryRow(baseCtx, `
		INSERT INTO webhook_subscriptions (name, team_slug, url, secret, all_events)
		VALUES ('priv-hook', 'vault-team', 'https://example.com/hook', 'supersecret123', TRUE)
		RETURNING id
	`).Scan(&realWebhookUUID); err != nil {
		t.Fatal(err)
	}

	scheme, err := kubernetes.NewScheme()
	if err != nil {
		t.Fatal(err)
	}
	watcherCtx, cancelWatchers := context.WithCancel(context.Background())
	t.Cleanup(cancelWatchers)

	mgr, err := watcher.NewManager(scheme, kubernetes.ClusterConfigMap{"dev": nil, "prod": nil}, log, watcher.WithClientCreator(fake.Clients(nil)))
	if err != nil {
		t.Fatal(err)
	}
	appWatcher := application.NewWatcher(watcherCtx, mgr)
	secretWatcher := secret.NewWatcher(watcherCtx, mgr)
	configWatcher := config.NewWatcher(watcherCtx, mgr)
	postgresWatcher := naisp.NewPostgresWatcher(watcherCtx, mgr)
	valkeyWatcher := valkey.NewWatcher(watcherCtx, mgr)
	naisValkeyWatcher := valkey.NewNaisValkeyWatcher(watcherCtx, mgr)
	naisOpenSearchWatcher := opensearch.NewNaisOpenSearchWatcher(watcherCtx, mgr)
	dynamicClients := mgr.GetDynamicClients()
	if !mgr.WaitForReady(watcherCtx) {
		t.Fatal("watchers not ready")
	}

	// Seed an existing Application "checkout" in payments/dev with priority=high.
	appGVR := schema.GroupVersionResource{Group: "nais.io", Version: "v1alpha1", Resource: "applications"}
	_, err = dynamicClients["dev"].Resource(appGVR).Namespace("payments").Create(baseCtx, &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "nais.io/v1alpha1",
			"kind":       "Application",
			"metadata": map[string]any{
				"name":      "checkout",
				"namespace": "payments",
				"labels": map[string]any{
					"priority": "high",
				},
			},
			"spec": map[string]any{
				"image": "ghcr.io/nais/checkout:v1",
			},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for range 50 {
		if _, err := appWatcher.Get("dev", "payments", "checkout"); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	t0 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	deadline := t0.Add(5 * time.Minute)
	currentNow := t0
	hookd := hookdfake.New()

	makeReqCtx := func(actor authz.AuthenticatedUser) context.Context {
		ctx := baseCtx
		ctx = database.NewLoaderContext(ctx, pool)
		ctx = activitylog.NewLoaderContext(ctx, pool)
		ctx = user.NewLoaderContext(ctx, pool)
		ctx = serviceaccount.NewLoaderContext(ctx, pool)
		ctx = team.NewLoaderContext(ctx, pool, nil)
		ctx = authz.NewLoaderContext(ctx, pool)
		ctx = deployment.NewLoaderContext(ctx, pool, hookd)
		ctx = usersync.NewLoaderContext(ctx, pool)
		ctx = webhook.NewLoaderContext(ctx, pool, nil)
		ctx = application.NewLoaderContext(ctx, appWatcher, nil, nil, log)
		ctx = naisp.NewLoaderContext(ctx, postgresWatcher, nil, "", "", "nav", dynamicClients)
		ctx = valkey.NewLoaderContext(ctx, "nav", valkeyWatcher, naisValkeyWatcher, nil, log)
		ctx = opensearch.NewLoaderContext(ctx, "nav", nil, naisOpenSearchWatcher, nil, log)
		ctx = secret.NewLoaderContext(ctx, secretWatcher, secret.CreatorFromClients(dynamicClients), dynamicClients, []string{"dev", "prod"}, log)
		ctx = config.NewLoaderContext(ctx, configWatcher, log)
		ctx = iam.NewContext(
			ctx,
			pool,
			iam.WithClock(func() time.Time { return currentNow }),
			iam.WithTeamGroupResolver(team.ListGoogleGroupByTeamSlugs),
		)
		ctx = authz.ContextWithActor(ctx, actor, nil)
		return ctx
	}

	tadminPrincipal := iam.UserPrincipal(tadminID, "tadmin@example.com")
	devPrincipal := iam.UserPrincipal(devUserID, "dev@example.com")
	tadminActor := &user.User{UUID: tadminID, Email: "tadmin@example.com", Admin: true}
	devActor := &user.User{UUID: devUserID, Email: "dev@example.com"}

	setupCtx := makeReqCtx(tadminActor)
	if _, err := iam.BootstrapTenantAdmin(setupCtx, tadminID, "preflight test"); err != nil {
		t.Fatal(err)
	}

	// Grant dev@example.com Application writer in payments/dev requiring priority=high, expiring at deadline.
	cond := `resource.environment == "dev" && "priority" in resource.labels && resource.labels["priority"] == "high"`
	if _, err := iam.GrantBinding(setupCtx, tadminPrincipal, iam.GrantBindingInput{
		Principal:    devPrincipal,
		RoleID:       iam.RoleIDApplicationWriter,
		ScopeType:    iam.ScopeTeam,
		TeamSlug:     &payments,
		ConditionCEL: &cond,
		ExpiresAt:    &deadline,
	}); err != nil {
		t.Fatal(err)
	}

	gqlSrv, err := graph.NewHandler(gengql.Config{Resolvers: graph.NewResolver("test", preflightTestTopic{}, graph.WithLogger(log))}, log)
	if err != nil {
		t.Fatal(err)
	}

	execGQL := func(actor authz.AuthenticatedUser, query string, vars map[string]any) map[string]any {
		payload, _ := json.Marshal(map[string]any{
			"query":     query,
			"variables": vars,
		})
		req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(payload)).WithContext(makeReqCtx(actor))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		gqlSrv.ServeHTTP(rec, req)
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal gql response (%s): %v", rec.Body.String(), err)
		}
		return out
	}

	t.Run("recipient directory search", func(t *testing.T) {
		if _, err := pool.Exec(baseCtx, `
			INSERT INTO service_accounts (name, description, team_slug) VALUES
				('search-bot-tenant', 'Tenant account', NULL),
				('search-bot-payments', 'Payments account', 'payments'),
				('search-bot-vault', 'Vault account', 'vault-team'),
				('other-bot', 'search-bot in the description only', 'payments')
		`); err != nil {
			t.Fatal(err)
		}

		got := execGQL(tadminActor, `query {
			byName: users(filter: {search: "  dMi  "}) { nodes { name } }
			byEmail: users(first: 1, filter: {search: "@EXAMPLE"}) {
				nodes { email }
				pageInfo { totalCount hasNextPage }
			}
			excluded: users(filter: {search: "dMi", sources: []}) { nodes { name } }
			tenant: serviceAccounts(filter: {search: "SEARCH-BOT"}) { nodes { name } }
			team(slug: "payments") {
				serviceAccounts(filter: {search: "SEARCH-BOT"}) { nodes { name } }
			}
		}`, nil)
		if got["errors"] != nil {
			t.Fatalf("recipient directory search: %v", got)
		}
		connection := func(field, value string) map[string]any {
			return map[string]any{"nodes": []any{map[string]any{field: value}}}
		}
		email := connection("email", "tadmin@example.com")
		email["pageInfo"] = map[string]any{"totalCount": float64(2), "hasNextPage": true}
		want := map[string]any{
			"byName":   connection("name", "Admin"),
			"byEmail":  email,
			"excluded": map[string]any{"nodes": []any{}},
			"tenant":   connection("name", "search-bot-tenant"),
			"team":     map[string]any{"serviceAccounts": connection("name", "search-bot-payments")},
		}
		if diff := cmp.Diff(want, got["data"]); diff != "" {
			t.Errorf("recipient directory search (-want +got):\n%s", diff)
		}
	})

	t.Run("grant recipient order across pages", func(t *testing.T) {
		teamSlug := slug.Slug("recipient-sort")
		if _, err := pool.Exec(baseCtx, `INSERT INTO teams (slug, purpose, slack_channel) VALUES ($1, 'recipient ordering', '#test')`, teamSlug); err != nil {
			t.Fatal(err)
		}
		var serviceID, unnamedID uuid.UUID
		if err := pool.QueryRow(baseCtx, `
			INSERT INTO service_accounts (name, description, team_slug)
			VALUES ('build-agent', 'Build agent', $1) RETURNING id`, teamSlug).Scan(&serviceID); err != nil {
			t.Fatal(err)
		}
		const unnamedEmail = "ada@example.test"
		if err := pool.QueryRow(baseCtx, `
			INSERT INTO users (name, email, external_id)
			VALUES ('', $1, 'test-unnamed-recipient') RETURNING id`, unnamedEmail).Scan(&unnamedID); err != nil {
			t.Fatal(err)
		}
		for _, principal := range []iam.Principal{
			devPrincipal,
			iam.ServiceAccountPrincipal(serviceID, "build-agent"),
			iam.UserPrincipal(unnamedID, unnamedEmail),
		} {
			if _, err := iam.GrantBinding(setupCtx, tadminPrincipal, iam.GrantBindingInput{
				Principal: principal, RoleID: iam.RoleIDApplicationWriter, ScopeType: iam.ScopeTeam, TeamSlug: &teamSlug,
			}); err != nil {
				t.Fatal(err)
			}
		}
		if err := iam.SyncRepositoryLink(setupCtx, teamSlug, "charlie/repo", nil, true); err != nil {
			t.Fatal(err)
		}

		const query = `query($after: Cursor, $filter: AccessGrantSubjectFilter) {
			team(slug: "recipient-sort") {
				accessGrantSubjects(first: 3, after: $after, filter: $filter) {
					nodes { audience repositoryName recipient {
						... on User { name email }
						... on ServiceAccount { name }
					} }
					pageInfo { endCursor hasNextPage }
				}
			}
		}`
		readPage := func(vars map[string]any, want []string, hasNext bool) any {
			t.Helper()
			got := execGQL(tadminActor, query, vars)
			if got["errors"] != nil {
				t.Fatalf("grant recipient order: %v", got)
			}
			connection := got["data"].(map[string]any)["team"].(map[string]any)["accessGrantSubjects"].(map[string]any)
			var order []string
			for _, entry := range connection["nodes"].([]any) {
				node := entry.(map[string]any)
				switch {
				case node["audience"] != nil:
					order = append(order, node["audience"].(string))
				case node["repositoryName"] != nil:
					order = append(order, node["repositoryName"].(string))
				case node["recipient"] != nil:
					recipient := node["recipient"].(map[string]any)
					name := recipient["name"].(string)
					if name == "" {
						name = recipient["email"].(string)
					}
					order = append(order, name)
				}
			}
			if diff := cmp.Diff(want, order); diff != "" {
				t.Errorf("grant recipient order (-want +got):\n%s", diff)
			}
			pageInfo := connection["pageInfo"].(map[string]any)
			if pageInfo["hasNextPage"] != hasNext {
				t.Errorf("hasNextPage = %v, want %v", pageInfo["hasNextPage"], hasNext)
			}
			return pageInfo["endCursor"]
		}
		after := readPage(nil, []string{"TEAM_OWNERS", "TEAM_MEMBERS", unnamedEmail}, true)
		readPage(map[string]any{"after": after}, []string{"build-agent", "charlie/repo", "Dev"}, false)
		readPage(map[string]any{"filter": map[string]any{"recipientTypes": []string{"USER", "SERVICE_ACCOUNT"}}},
			[]string{unnamedEmail, "build-agent", "Dev"}, false)
	})

	t.Run("tenant grant subjects", func(t *testing.T) {
		role, err := iam.CreateRole(setupCtx, tadminPrincipal, iam.CreateRoleInput{
			OwnerScope: iam.RoleOwnerTenant, Name: "Tenant subject job editor", Permissions: []iam.Permission{"jobs.update"},
		})
		if err != nil {
			t.Fatal(err)
		}
		var accountID uuid.UUID
		const accountName = "tenant-subject-queue"
		if err := pool.QueryRow(baseCtx, `INSERT INTO service_accounts (name, description) VALUES ($1, 'Grant recipients test') RETURNING id`, accountName).Scan(&accountID); err != nil {
			t.Fatal(err)
		}
		grant := func(ctx context.Context, input iam.GrantBindingInput) uuid.UUID {
			t.Helper()
			input.ScopeType = iam.ScopeTenant
			binding, err := iam.GrantBinding(ctx, tadminPrincipal, input)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := pool.Exec(baseCtx, `DELETE FROM iam_bindings WHERE id = $1`, binding.ID); err != nil {
					t.Error(err)
				}
			})
			return binding.ID
		}
		grant(setupCtx, iam.GrantBindingInput{Audience: iam.AudienceAllUsers, RoleID: iam.RoleIDTeamCreator})
		grant(setupCtx, iam.GrantBindingInput{Principal: iam.ServiceAccountPrincipal(accountID, accountName), RoleID: role.ID})
		grant(setupCtx, iam.GrantBindingInput{Principal: devPrincipal, RoleID: role.ID})
		grant(setupCtx, iam.GrantBindingInput{Principal: devPrincipal, RoleID: role.ID, ExpiresAt: &deadline, ConditionCEL: new(`resource.environment == "dev"`)})
		revoked := grant(setupCtx, iam.GrantBindingInput{Principal: devPrincipal, RoleID: role.ID})
		if _, err := iam.RevokeBinding(setupCtx, tadminPrincipal, iam.RevokeBindingInput{BindingID: revoked}); err != nil {
			t.Fatal(err)
		}
		previous := iam.NewContext(setupCtx, pool, iam.WithClock(func() time.Time { return t0.Add(-time.Hour) }))
		grant(previous, iam.GrantBindingInput{Principal: devPrincipal, RoleID: role.ID, ExpiresAt: &t0})

		const query = `query($after: Cursor, $filter: AccessGrantSubjectFilter) {
			accessGrantSubjects(first: 3, after: $after, filter: $filter) {
				edges { node {
					id audience recipient { ... on User { name } ... on ServiceAccount { name } }
					grants { nodes { scope roleID } }
				} }
				pageInfo { endCursor hasNextPage totalCount }
				facets {
					recipientTypes { value count }
					managed { value count }
					roles(filter: {search: "TENANT SUBJECT"}) { nodes { name count } }
				}
			}
		}`
		if got := execGQL(devActor, query, nil); !strings.Contains(fmt.Sprint(got["errors"]), "You do not have permission to manage access in this scope.") || got["data"] != nil {
			t.Fatalf("team-level access must not authorize the tenant list: %v", got)
		}
		read := func(vars map[string]any, names []string, total int, hasNext bool) (map[string]any, []map[string]any) {
			t.Helper()
			got := execGQL(tadminActor, query, vars)
			if got["errors"] != nil {
				t.Fatalf("tenant grant subjects: %v", got)
			}
			conn := got["data"].(map[string]any)["accessGrantSubjects"].(map[string]any)
			info := conn["pageInfo"].(map[string]any)
			if info["totalCount"] != float64(total) || info["hasNextPage"] != hasNext {
				t.Errorf("tenant subject pagination: %v", info)
			}
			var labels []string
			var nodes []map[string]any
			for _, edge := range conn["edges"].([]any) {
				node := edge.(map[string]any)["node"].(map[string]any)
				nodes = append(nodes, node)
				if audience, ok := node["audience"].(string); ok && node["recipient"] == nil {
					labels = append(labels, audience)
				} else if recipient, ok := node["recipient"].(map[string]any); ok {
					labels = append(labels, recipient["name"].(string))
				} else {
					t.Fatalf("unexpected tenant subject: %v", node)
				}
				for _, item := range node["grants"].(map[string]any)["nodes"].([]any) {
					if grant := item.(map[string]any); grant["scope"] != "TENANT" {
						t.Errorf("tenant subject included a team grant: %v", grant)
					}
				}
			}
			if diff := cmp.Diff(names, labels); diff != "" {
				t.Fatalf("tenant recipient order (-want +got):\n%s", diff)
			}
			return conn, nodes
		}
		first, _ := read(nil, []string{"TENANT_USERS", "Admin", "ALL_USERS"}, 5, true)
		facet := func(value any, count float64) any { return map[string]any{"value": value, "count": count} }
		wantFacets := map[string]any{
			"recipientTypes": []any{facet("USER", 2), facet("SERVICE_ACCOUNT", 1), facet("GROUP", 2), facet("REPOSITORY", 0)},
			"managed":        []any{facet(false, 4), facet(true, 1)},
			"roles":          map[string]any{"nodes": []any{map[string]any{"name": role.Name, "count": float64(2)}}},
		}
		if diff := cmp.Diff(wantFacets, first["facets"]); diff != "" {
			t.Errorf("tenant facets across all pages (-want +got):\n%s", diff)
		}
		_, second := read(map[string]any{"after": first["pageInfo"].(map[string]any)["endCursor"]}, []string{"Dev", accountName}, 5, false)
		dev := second[0]
		roleID := (&iam.AccessRole{RoleDefinition: role}).ID().String()
		if diff := cmp.Diff([]any{
			map[string]any{"scope": "TENANT", "roleID": roleID},
			map[string]any{"scope": "TENANT", "roleID": roleID},
		}, dev["grants"].(map[string]any)["nodes"]); diff != "" {
			t.Errorf("expected both active tenant grants and no team or historical grants (-want +got):\n%s", diff)
		}
		read(map[string]any{"filter": map[string]any{
			"search": "  DEV@EX  ", "recipientTypes": []string{"USER", "SERVICE_ACCOUNT"}, "roleIDs": []string{roleID},
			"managed": false, "conditional": true, "expiresBefore": deadline.Format(time.RFC3339),
		}}, []string{"Dev"}, 1, false)
		read(map[string]any{"filter": map[string]any{"search": "ALL USERS"}}, []string{"ALL_USERS"}, 1, false)
		read(map[string]any{"filter": map[string]any{"search": "ALL TENANT USERS"}}, []string{"TENANT_USERS"}, 1, false)

		const nodeQuery = `query($id: ID!) { node(id: $id) { ... on AccessGrantSubject { id recipient { ... on User { name } } } } }`
		vars := map[string]any{"id": dev["id"]}
		resolved := execGQL(tadminActor, nodeQuery, vars)
		wantNode := map[string]any{"node": map[string]any{"id": dev["id"], "recipient": dev["recipient"]}}
		if resolved["errors"] != nil || !cmp.Equal(wantNode, resolved["data"]) {
			t.Errorf("tenant subject node lookup: %v", resolved)
		}
		if denied := execGQL(devActor, nodeQuery, vars); !strings.Contains(fmt.Sprint(denied["errors"]), "Resource not found.") {
			t.Errorf("tenant subject node should not be visible without tenant read access: %v", denied)
		}
	})

	t.Run("team grant subjects with inheritance", func(t *testing.T) {
		grant := func(ctx context.Context, input iam.GrantBindingInput) *iam.Binding {
			t.Helper()
			input.Principal = devPrincipal
			input.ScopeType = iam.ScopeTenant
			binding, err := iam.GrantBinding(ctx, tadminPrincipal, input)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := pool.Exec(baseCtx, `DELETE FROM iam_bindings WHERE id = $1`, binding.ID); err != nil {
					t.Error(err)
				}
			})
			return binding
		}
		roleID := iam.RoleIDApplicationWriter
		matching := grant(setupCtx, iam.GrantBindingInput{
			RoleID: roleID, ConditionCEL: new(`resource.team == "payments" && (resource.environment == "dev" || "app" in resource.labels)`),
		})
		grant(setupCtx, iam.GrantBindingInput{
			RoleID: roleID, ConditionCEL: new(`resource.team == "vault-team" && resource.environment == "dev"`),
		})
		grant(setupCtx, iam.GrantBindingInput{RoleID: iam.RoleIDTeamCreator})
		revoked := grant(setupCtx, iam.GrantBindingInput{RoleID: roleID})
		if _, err := iam.RevokeBinding(setupCtx, tadminPrincipal, iam.RevokeBindingInput{BindingID: revoked.ID}); err != nil {
			t.Fatal(err)
		}
		previous := iam.NewContext(setupCtx, pool, iam.WithClock(func() time.Time { return t0.Add(-time.Hour) }))
		grant(previous, iam.GrantBindingInput{RoleID: roleID, ExpiresAt: &t0})

		const query = `query($inheritance: TeamAccessGrantInheritance, $first: Int, $after: Cursor, $filter: AccessGrantSubjectFilter = {search:"dev@example.com"}) {
			team(slug: "payments") {
				accessGrantSubjects(inheritance: $inheritance, filter: $filter, first: $first, after: $after) {
					nodes { id scope recipient { ... on User { email } } grants { nodes { id scope condition } } }
					pageInfo { totalCount endCursor hasNextPage }
					facets { recipientTypes { value count } }
				}
			}
		}`
		read := func(actor authz.AuthenticatedUser, vars map[string]any) map[string]any {
			t.Helper()
			got := execGQL(actor, query, vars)
			if got["errors"] != nil {
				t.Fatalf("team grants (%v): %v", vars, got)
			}
			return got["data"].(map[string]any)["team"].(map[string]any)["accessGrantSubjects"].(map[string]any)
		}
		onlySubject := func(conn map[string]any, scope string) map[string]any {
			t.Helper()
			nodes := conn["nodes"].([]any)
			if len(nodes) != 1 {
				t.Fatalf("expected one %s row: %v", scope, conn)
			}
			node := nodes[0].(map[string]any)
			if node["scope"] != scope || node["recipient"].(map[string]any)["email"] != "dev@example.com" {
				t.Fatalf("expected dev's %s row: %v", scope, node)
			}
			return node
		}
		grantsOf := func(node map[string]any) []any { return node["grants"].(map[string]any)["nodes"].([]any) }
		direct := onlySubject(read(devActor, nil), "TEAM")
		if explicit := onlySubject(read(devActor, map[string]any{"inheritance": "TEAM_ONLY"}), "TEAM"); !cmp.Equal(direct, explicit) {
			t.Errorf("the default must continue to show only grants issued on the team: %v", explicit)
		}
		if grants := grantsOf(direct); len(grants) != 1 || grants[0].(map[string]any)["scope"] != "TEAM" {
			t.Fatalf("unexpected direct grants: %v", grants)
		}
		inherited := onlySubject(read(tadminActor, map[string]any{"inheritance": "INHERITED_ONLY"}), "TENANT")
		wantInherited := map[string]any{
			"id": (&iam.AccessGrant{Binding: matching}).ID().String(), "scope": "TENANT", "condition": *matching.ConditionCEL,
		}
		if diff := cmp.Diff([]any{wantInherited}, grantsOf(inherited)); diff != "" {
			t.Errorf("inherited grants (-want +got):\n%s", diff)
		}
		if direct["id"] == inherited["id"] {
			t.Fatalf("rows for the same recipient must have different IDs: %v", direct["id"])
		}
		first := read(tadminActor, map[string]any{"inheritance": "INCLUDE_INHERITED", "first": 1})
		info := first["pageInfo"].(map[string]any)
		if info["totalCount"] != float64(2) || info["hasNextPage"] != true || !cmp.Equal(onlySubject(first, "TEAM"), direct) {
			t.Fatalf("the team row should come first, with the inherited row on the next page: %v", first)
		}
		if facets := first["facets"].(map[string]any)["recipientTypes"].([]any); !slices.ContainsFunc(facets, func(f any) bool {
			return cmp.Equal(f, map[string]any{"value": "USER", "count": float64(2)})
		}) {
			t.Errorf("the user facet should count both rows, including the next page: %v", facets)
		}
		next := read(tadminActor, map[string]any{"inheritance": "INCLUDE_INHERITED", "first": 1, "after": info["endCursor"]})
		if next["pageInfo"].(map[string]any)["hasNextPage"] != false || !cmp.Equal(onlySubject(next, "TENANT"), inherited) {
			t.Errorf("the inherited row should be separate and keep its inherited-only ID: %v", next)
		}
		filtered := read(tadminActor, map[string]any{
			"inheritance": "INCLUDE_INHERITED",
			"filter":      map[string]any{"search": "dev@example.com", "expiresBefore": deadline.Format(time.RFC3339)},
		})
		if !cmp.Equal(onlySubject(filtered, "TEAM"), direct) {
			t.Errorf("the expiry filter must not also select the recipient's non-expiring inherited row: %v", filtered)
		}

		const nodeQuery = `query($id: ID!) {
			node(id: $id) {
				... on AccessGrantSubject {
					id scope recipient { ... on User { email } }
					grants { nodes { id scope condition } }
				}
			}
		}`
		checkNode := func(actor authz.AuthenticatedUser, want map[string]any) {
			t.Helper()
			got := execGQL(actor, nodeQuery, map[string]any{"id": want["id"]})
			if got["errors"] != nil || !cmp.Equal(got["data"].(map[string]any)["node"], want) {
				t.Errorf("node lookup should return only grants from its own row: %v", got)
			}
		}
		checkNode(devActor, direct)
		checkNode(tadminActor, inherited)
		for _, mode := range []string{"INCLUDE_INHERITED", "INHERITED_ONLY"} {
			if denied := execGQL(devActor, query, map[string]any{"inheritance": mode}); !strings.Contains(fmt.Sprint(denied["errors"]), "You do not have permission") {
				t.Errorf("%s must require tenant read access: %v", mode, denied)
			}
		}
		if denied := execGQL(devActor, nodeQuery, map[string]any{"id": inherited["id"]}); !strings.Contains(fmt.Sprint(denied["errors"]), "Resource not found.") {
			t.Errorf("inherited subject lookup must also require tenant read access: %v", denied)
		}
	})

	t.Run("Valkey creation availability and exact authorization", func(t *testing.T) {
		const availabilityQuery = `query($team: Slug!) {
			viewerAccess(checks:[
				{permission: "valkeys.create", teamSlug: $team, checkAvailability: true}
				{permission: "valkeys.create", teamSlug: $team}
			]) { availability allowed decision }
		}`
		checkAvailability := func(team slug.Slug, want string) {
			t.Helper()
			got := execGQL(devActor, availabilityQuery, map[string]any{"team": team})
			if got["errors"] != nil {
				t.Fatalf("availability query: %v", got)
			}
			if diff := cmp.Diff([]any{
				map[string]any{"availability": want, "allowed": false, "decision": "UNRESOLVED_ATTRIBUTES"},
				map[string]any{"availability": nil, "allowed": false, "decision": "UNRESOLVED_ATTRIBUTES"},
			}, got["data"].(map[string]any)["viewerAccess"]); diff != "" {
				t.Errorf("availability for %s (-want +got):\n%s", team, diff)
			}
		}
		grant := func(condition string) *iam.Binding {
			t.Helper()
			binding, err := iam.GrantBinding(setupCtx, tadminPrincipal, iam.GrantBindingInput{
				Principal: devPrincipal, RoleID: iam.RoleIDValkeyWriter, ScopeType: iam.ScopeTeam, TeamSlug: &payments,
				ConditionCEL: &condition,
			})
			if err != nil {
				t.Fatal(err)
			}
			return binding
		}
		revoke := func(binding *iam.Binding) {
			t.Helper()
			if _, err := iam.RevokeBinding(setupCtx, tadminPrincipal, iam.RevokeBindingInput{BindingID: binding.ID}); err != nil {
				t.Fatal(err)
			}
		}
		checkAvailability(payments, "UNAVAILABLE")
		for _, test := range []struct{ condition, want string }{
			{`resource.environment == "dev"`, "AVAILABLE"},
			{`resource.environment == "unsupported" && resource.name.startsWith("cache-")`, "UNAVAILABLE"},
			{`"tier" in resource.labels`, "UNAVAILABLE"},
		} {
			binding := grant(test.condition)
			checkAvailability(payments, test.want)
			revoke(binding)
		}
		binding := grant(`resource.environment == "dev" && resource.name.startsWith("cache-")`)
		defer revoke(binding)
		checkAvailability(payments, "NEEDS_INPUT")
		checkAvailability("vault-team", "UNAVAILABLE")
		otherEnvironment := grant(`resource.environment == "prod"`)
		checkAvailability(payments, "AVAILABLE")
		revoke(otherEnvironment)

		const exactQuery = `query($env: String!, $name: String!) {
			viewerAccess(checks:[{permission: "valkeys.create", teamSlug: "payments",
				environmentName: $env, resourceName: $name, proposedLabels: []}]) { availability allowed }
		}`
		const create = `mutation($env: String!, $name: String!) {
			createValkey(input:{teamSlug: "payments", environmentName: $env, name: $name, tier: SINGLE_NODE, memory: GB_1}) {
				valkey { name }
			}
		}`
		for _, test := range []struct {
			env, name string
			allowed   bool
		}{
			{"dev", "no-prefix", false},
			{"prod", "cache-prod", false},
			{"dev", "cache-dev", true},
		} {
			vars := map[string]any{"env": test.env, "name": test.name}
			got := execGQL(devActor, exactQuery, vars)
			if got["errors"] != nil {
				t.Fatalf("exact query for %v: %v", vars, got)
			}
			if diff := cmp.Diff([]any{map[string]any{"availability": nil, "allowed": test.allowed}}, got["data"].(map[string]any)["viewerAccess"]); diff != "" {
				t.Errorf("exact query for %v (-want +got):\n%s", vars, diff)
			}
			if got := execGQL(devActor, create, vars); (got["errors"] == nil) != test.allowed {
				t.Errorf("createValkey for %v: expected allowed=%t, got %v", vars, test.allowed, got)
			}
		}
	})

	t.Run("OpenSearch and Postgres creation availability", func(t *testing.T) {
		role, err := iam.CreateRole(setupCtx, tadminPrincipal, iam.CreateRoleInput{
			OwnerScope: iam.RoleOwnerTeam, OwnerTeamSlug: &payments, Name: "Database creation",
			Permissions: []iam.Permission{opensearch.PermissionCreate, naisp.PermissionCreate},
		})
		if err != nil {
			t.Fatal(err)
		}
		const query = `query {
			viewerAccess(checks:[
				{permission: "opensearches.create", teamSlug: "payments", checkAvailability: true}
				{permission: "postgres.create", teamSlug: "payments", checkAvailability: true}
			]) { availability allowed decision }
		}`
		for _, tc := range []struct {
			condition string
			want      []string
		}{
			{`resource.environment == "dev"`, []string{"AVAILABLE", "AVAILABLE"}},
			{`resource.environment == "unsupported" && resource.name.startsWith("db-")`, []string{"UNAVAILABLE", "UNAVAILABLE"}},
			{`"tier" in resource.labels`, []string{"UNAVAILABLE", "NEEDS_INPUT"}},
		} {
			binding, err := iam.GrantBinding(setupCtx, tadminPrincipal, iam.GrantBindingInput{
				Principal: devPrincipal, RoleID: role.ID, ScopeType: iam.ScopeTeam, TeamSlug: &payments,
				ConditionCEL: &tc.condition,
			})
			if err != nil {
				t.Fatal(err)
			}
			got := execGQL(devActor, query, nil)
			if _, err := iam.RevokeBinding(setupCtx, tadminPrincipal, iam.RevokeBindingInput{BindingID: binding.ID}); err != nil {
				t.Fatal(err)
			}
			if got["errors"] != nil {
				t.Fatalf("availability query: %v", got)
			}
			var want []any
			for _, availability := range tc.want {
				want = append(want, map[string]any{"availability": availability, "allowed": false, "decision": "UNRESOLVED_ATTRIBUTES"})
			}
			if diff := cmp.Diff(want, got["data"].(map[string]any)["viewerAccess"]); diff != "" {
				t.Errorf("availability with %s (-want +got):\n%s", tc.condition, diff)
			}
		}
	})

	t.Run("Secret and Config creation availability", func(t *testing.T) {
		role, err := iam.CreateRole(setupCtx, tadminPrincipal, iam.CreateRoleInput{
			OwnerScope: iam.RoleOwnerTeam, OwnerTeamSlug: &payments, Name: "Workload configuration creation",
			Permissions: []iam.Permission{secret.PermissionCreate, config.PermissionCreate},
		})
		if err != nil {
			t.Fatal(err)
		}
		const query = `query {
			viewerAccess(checks:[
				{permission: "secrets.create", teamSlug: "payments", checkAvailability: true}
				{permission: "configs.create", teamSlug: "payments", checkAvailability: true}
			]) { availability allowed decision }
		}`
		for _, tc := range []struct {
			condition string
			secret    string
			config    string
		}{
			{`resource.environment == "dev"`, "AVAILABLE", "AVAILABLE"},
			{`resource.environment == "dev" && resource.name.startsWith("new-")`, "NEEDS_INPUT", "NEEDS_INPUT"},
			{`resource.environment == "unsupported" && resource.name.startsWith("new-")`, "UNAVAILABLE", "UNAVAILABLE"},
			{`"tier" in resource.labels`, "UNAVAILABLE", "NEEDS_INPUT"},
		} {
			binding, err := iam.GrantBinding(setupCtx, tadminPrincipal, iam.GrantBindingInput{
				Principal: devPrincipal, RoleID: role.ID, ScopeType: iam.ScopeTeam, TeamSlug: &payments,
				ConditionCEL: &tc.condition,
			})
			if err != nil {
				t.Fatal(err)
			}
			got := execGQL(devActor, query, nil)
			if _, err := iam.RevokeBinding(setupCtx, tadminPrincipal, iam.RevokeBindingInput{BindingID: binding.ID}); err != nil {
				t.Fatal(err)
			}
			if got["errors"] != nil {
				t.Fatalf("availability query: %v", got)
			}
			want := []any{
				map[string]any{"availability": tc.secret, "allowed": false, "decision": "UNRESOLVED_ATTRIBUTES"},
				map[string]any{"availability": tc.config, "allowed": false, "decision": "UNRESOLVED_ATTRIBUTES"},
			}
			if diff := cmp.Diff(want, got["data"].(map[string]any)["viewerAccess"]); diff != "" {
				t.Errorf("availability with %s (-want +got):\n%s", tc.condition, diff)
			}
		}
	})

	t.Run("Custom role creation availability is scoped", func(t *testing.T) {
		role, err := iam.CreateRole(setupCtx, tadminPrincipal, iam.CreateRoleInput{
			OwnerScope: iam.RoleOwnerTeam, OwnerTeamSlug: &payments, Name: "Custom role creator",
			Permissions: []iam.Permission{iam.PermissionIAMRolesCreate},
		})
		if err != nil {
			t.Fatal(err)
		}
		const query = `query {
			viewerAccess(checks:[
				{permission: "iam.roles.create", teamSlug: "payments", checkAvailability: true}
				{permission: "iam.roles.create", checkAvailability: true}
			]) { availability allowed }
		}`
		check := func(actor authz.AuthenticatedUser, team, tenant string) {
			t.Helper()
			got := execGQL(actor, query, nil)
			if got["errors"] != nil {
				t.Fatalf("availability query: %v", got)
			}
			want := []any{
				map[string]any{"availability": team, "allowed": false},
				map[string]any{"availability": tenant, "allowed": false},
			}
			if diff := cmp.Diff(want, got["data"].(map[string]any)["viewerAccess"]); diff != "" {
				t.Errorf("role creation availability (-want +got):\n%s", diff)
			}
		}
		check(devActor, "UNAVAILABLE", "UNAVAILABLE")
		check(tadminActor, "AVAILABLE", "AVAILABLE")
		for _, tc := range []struct {
			condition *string
			want      string
		}{
			{new(`resource.name.startsWith("app-")`), "NEEDS_INPUT"},
			{nil, "AVAILABLE"},
		} {
			binding, err := iam.GrantBinding(setupCtx, tadminPrincipal, iam.GrantBindingInput{
				Principal: devPrincipal, RoleID: role.ID, ScopeType: iam.ScopeTeam, TeamSlug: &payments,
				ConditionCEL: tc.condition,
			})
			if err != nil {
				t.Fatal(err)
			}
			check(devActor, tc.want, "UNAVAILABLE")
			if _, err := iam.RevokeBinding(setupCtx, tadminPrincipal, iam.RevokeBindingInput{BindingID: binding.ID}); err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("Valkey credential checks use live service labels", func(t *testing.T) {
		role, err := iam.CreateRole(setupCtx, tadminPrincipal, iam.CreateRoleInput{
			OwnerScope: iam.RoleOwnerTeam, OwnerTeamSlug: &payments, Name: "Valkey credentials",
			Permissions: []iam.Permission{valkey.PermissionCredentialsCreate},
		})
		if err != nil {
			t.Fatal(err)
		}
		condition := `resource.labels["tier"] == "sandbox"`
		if _, err := iam.GrantBinding(setupCtx, tadminPrincipal, iam.GrantBindingInput{
			Principal: devPrincipal, RoleID: role.ID, ScopeType: iam.ScopeTeam, TeamSlug: &payments,
			ConditionCEL: &condition,
		}); err != nil {
			t.Fatal(err)
		}
		addService := func(group, version, name string) {
			t.Helper()
			gvr := schema.GroupVersionResource{Group: group, Version: version, Resource: "valkeys"}
			obj := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": group + "/" + version, "kind": "Valkey",
				"metadata": map[string]any{"name": name, "namespace": payments.String(), "labels": map[string]any{"tier": "sandbox"}},
			}}
			if _, err := dynamicClients["dev"].Resource(gvr).Namespace(payments.String()).Create(baseCtx, obj, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		addService("nais.io", "v1", "sandbox")
		const preflight = `{ viewerAccess(checks:[{permission:"valkeys.credentials.create", teamSlug:"payments",
			environmentName:"dev", resourceName:"valkey-payments-sandbox"}]) { allowed } }`
		const issue = `mutation { createValkeyCredentials(input:{teamSlug:"payments", environmentName:"dev",
			instanceName:"sandbox", ttl:"31d", permission:READ}) { credentials { username } } }`
		check := func(allowed bool, mutationError string) {
			t.Helper()
			result := execGQL(devActor, preflight, nil)
			if result["errors"] != nil || !cmp.Equal(result["data"].(map[string]any)["viewerAccess"], []any{map[string]any{"allowed": allowed}}) {
				t.Errorf("expected credential preflight allowed=%t, got %v", allowed, result)
			}
			if result := execGQL(devActor, issue, nil); !strings.Contains(fmt.Sprint(result["errors"]), mutationError) {
				t.Errorf("expected credential mutation error containing %q, got %v", mutationError, result)
			}
		}
		check(true, "TTL exceeds maximum")
		addService("aiven.io", "v1alpha1", "valkey-payments-sandbox")
		check(false, "valkeys.credentials.create")
	})

	t.Run("deployment key permission matches preflight", func(t *testing.T) {
		rotate := `mutation { changeDeploymentKey(input:{teamSlug:"payments"}) { deploymentKey { id } } }`
		if got := execGQL(devActor, rotate, nil); got["errors"] == nil {
			t.Fatalf("caller without IAM grant rotated a deployment key: %v", got)
		}
		condition := `resource.name == "deploy-key"`
		if _, err := iam.GrantBinding(setupCtx, tadminPrincipal, iam.GrantBindingInput{
			Principal: devPrincipal, RoleID: iam.RoleIDDeployKeyViewer, ScopeType: iam.ScopeTeam, TeamSlug: &payments,
			ConditionCEL: &condition,
		}); err != nil {
			t.Fatal(err)
		}
		query := `{ viewerAccess(checks:[{permission:"deploy_keys.update",teamSlug:"payments"}]) { allowed } }`
		result := execGQL(devActor, query, nil)
		if result["errors"] != nil || result["data"].(map[string]any)["viewerAccess"].([]any)[0].(map[string]any)["allowed"] != true {
			t.Fatalf("expected IAM to allow rotation in preflight: %v", result)
		}
		result = execGQL(devActor, rotate, nil)
		if result["errors"] != nil {
			t.Fatalf("IAM grant should allow rotation: %v", result)
		}
		id := result["data"].(map[string]any)["changeDeploymentKey"].(map[string]any)["deploymentKey"].(map[string]any)["id"]
		result = execGQL(devActor, `query($id:ID!) { node(id:$id) { id } team(slug:"payments") { deploymentKey { id } } }`, map[string]any{"id": id})
		if result["errors"] != nil {
			t.Fatalf("IAM read grant should allow both deployment key lookups: %v", result)
		}
	})

	t.Run("tenant log reads require the effective permission", func(t *testing.T) {
		query := `{
			viewerAccess(checks:[{permission:"usersync.read"}]) { allowed }
			userSyncLog(first:1) { nodes { id } }
		}`
		if got := execGQL(devActor, query, nil); got["errors"] == nil {
			t.Fatalf("caller without IAM grant read the sync log: %v", got)
		}
		role, err := iam.CreateRole(setupCtx, tadminPrincipal, iam.CreateRoleInput{
			OwnerScope: iam.RoleOwnerTenant, Name: "Sync log reader", Permissions: []iam.Permission{usersync.PermissionRead},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := iam.GrantBinding(setupCtx, tadminPrincipal, iam.GrantBindingInput{
			Principal: devPrincipal, RoleID: role.ID, ScopeType: iam.ScopeTenant,
		}); err != nil {
			t.Fatal(err)
		}
		result := execGQL(devActor, query, nil)
		if result["errors"] != nil || result["data"].(map[string]any)["viewerAccess"].([]any)[0].(map[string]any)["allowed"] != true {
			t.Errorf("tenant IAM grant should allow sync log list and preflight: %v", result)
		}
	})

	t.Run("secret policy covers the returned object", func(t *testing.T) {
		var ownerID uuid.UUID
		if err := pool.QueryRow(baseCtx, `INSERT INTO users (name, email, external_id) VALUES ('Owner', 'secret-owner@example.com', 'test-owner') RETURNING id`).Scan(&ownerID); err != nil {
			t.Fatal(err)
		}
		owner := iam.UserPrincipal(ownerID, "secret-owner@example.com")
		if _, err := iam.GrantBinding(setupCtx, tadminPrincipal, iam.GrantBindingInput{
			Principal: owner, RoleID: iam.RoleIDTeamOwner, ScopeType: iam.ScopeTeam, TeamSlug: &payments,
		}); err != nil {
			t.Fatal(err)
		}
		role, err := iam.CreateRole(setupCtx, owner, iam.CreateRoleInput{
			OwnerScope: iam.RoleOwnerTeam, OwnerTeamSlug: &payments, Name: "Scoped secret reader",
			Permissions: []iam.Permission{secret.PermissionReadValues},
		})
		if err != nil {
			t.Fatal(err)
		}
		condition := `resource.labels["tier"] == "shared"`
		if _, err := iam.GrantBinding(setupCtx, owner, iam.GrantBindingInput{
			Principal: devPrincipal, RoleID: role.ID, ScopeType: iam.ScopeTeam, TeamSlug: &payments, ConditionCEL: &condition,
		}); err != nil {
			t.Fatal(err)
		}

		gvr := schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
		obj := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "v1", "kind": "Secret",
			"metadata": map[string]any{"name": "relabelled", "namespace": "payments", "labels": map[string]any{"tier": "shared"}},
			"data":     map[string]any{"value": "dGVzdA=="},
		}}
		live := dynamicClients["dev"].Resource(gvr).Namespace("payments")
		if _, err := live.Create(baseCtx, obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		relabelled := func(ctx context.Context, env string) (dynamic.NamespaceableResourceInterface, error) {
			changed, err := live.Get(ctx, "relabelled", metav1.GetOptions{})
			if err != nil {
				return nil, err
			}
			changed.SetLabels(map[string]string{"tier": "private"})
			if _, err := live.Update(ctx, changed, metav1.UpdateOptions{}); err != nil {
				return nil, err
			}
			return dynamicClients[env].Resource(gvr), nil
		}
		input := secret.ViewSecretValuesInput{Team: payments, Environment: "dev", Name: "relabelled", Reason: "Validate scoped read"}
		ctx := secret.NewLoaderContext(makeReqCtx(devActor), secretWatcher, relabelled, dynamicClients, []string{"dev", "prod"}, log)
		if payload, err := secret.ViewSecretValues(ctx, input); payload != nil || !errors.Is(err, iam.ErrPermissionDenied) {
			t.Errorf("expected a reauthorization denial, payload returned=%v, error=%v", payload != nil, err)
		}
		var count int
		if err := pool.QueryRow(baseCtx, `SELECT COUNT(*) FROM activity_log_entries WHERE resource_name = 'relabelled'`).Scan(&count); err != nil || count != 0 {
			t.Errorf("denied view should not record successful access, count=%d, error=%v", count, err)
		}
	})

	t.Run("role deletion with active grants", func(t *testing.T) {
		role, err := iam.CreateRole(setupCtx, tadminPrincipal, iam.CreateRoleInput{
			OwnerScope: iam.RoleOwnerTenant, Name: "Assigned job editor", Permissions: []iam.Permission{"jobs.update"},
		})
		if err != nil {
			t.Fatal(err)
		}
		grant, err := iam.GrantBinding(setupCtx, tadminPrincipal, iam.GrantBindingInput{
			Principal: devPrincipal, RoleID: role.ID, ScopeType: iam.ScopeTenant,
		})
		if err != nil {
			t.Fatal(err)
		}
		const mutation = `mutation($roleID: ID!) {
			deleteAccessRole(input: {roleID: $roleID}) { deletedID }
		}`
		roleID := (&iam.AccessRole{RoleDefinition: role}).ID().String()
		vars := map[string]any{"roleID": roleID}
		result := execGQL(tadminActor, mutation, vars)
		gotErrors, _ := result["errors"].([]any)
		if len(gotErrors) != 1 {
			t.Fatalf("expected one role deletion error: %v", result)
		}
		gotError := gotErrors[0].(map[string]any)
		delete(gotError, "locations")
		wantError := map[string]any{
			"message":    "This role has active grants. Revoke them before deleting the role.",
			"path":       []any{"deleteAccessRole"},
			"extensions": map[string]any{"code": "ROLE_IN_USE"},
		}
		if diff := cmp.Diff(wantError, gotError); diff != "" {
			t.Fatalf("blocked role deletion (-want +got):\n%s", diff)
		}
		if _, err := iam.RevokeBinding(setupCtx, tadminPrincipal, iam.RevokeBindingInput{BindingID: grant.ID}); err != nil {
			t.Fatalf("grant should still be revocable after deletion was blocked: %v", err)
		}
		result = execGQL(tadminActor, mutation, vars)
		wantData := map[string]any{"deleteAccessRole": map[string]any{"deletedID": roleID}}
		if result["errors"] != nil || !cmp.Equal(wantData, result["data"]) {
			t.Fatalf("deleting an unused role: %v", result)
		}
	})

	t.Run("access management", func(t *testing.T) {
		run := func(actor authz.AuthenticatedUser, query string, vars map[string]any) map[string]any {
			t.Helper()
			result := execGQL(actor, query, vars)
			if result["errors"] != nil {
				t.Fatalf("unexpected GraphQL errors: %v", result["errors"])
			}
			return result["data"].(map[string]any)
		}
		create := `mutation { createAccessRole(input: {
			teamSlug: "vault-team", name: "Vault job editor", description: "Limited access", permissions: ["jobs.update"]
		}) { role { id name permissions category grantScopes } } }`
		set := `mutation($input: SetAccessGrantsInput!) {
			setAccessGrants(input: $input) {
				recipient { ... on User { id } ... on ServiceAccount { id } }
				grants { revision nodes { id roleID recipientID expiresAt condition managed scope teamSlug } }
			}
		}`
		list := `query($id: ID!, $team: Slug) {
			node(id: $id) {
				... on User { accessGrants(filter: {teamSlug: $team}) { revision nodes { id roleID } } }
				... on ServiceAccount { accessGrants(filter: {teamSlug: $team}) { revision nodes { id roleID } } }
			}
		}`
		recipientID := devActor.ID().String()
		initialRead := run(devActor, list, map[string]any{"id": recipientID, "team": "vault-team"})
		if got := initialRead["node"].(map[string]any)["accessGrants"].(map[string]any)["nodes"].([]any); len(got) != 0 {
			t.Fatalf("expected no prior grants on the team: %v", got)
		}
		preflight := run(devActor, `{
			viewerAccess(checks:[
				{permission: "iam.bindings.read", teamSlug: "vault-team"}
				{permission: "iam.bindings.read"}
				{permission: "iam.bindings.manage", teamSlug: "vault-team"}
			]) { allowed }
		}`, nil)["viewerAccess"]
		wantAccess := []any{map[string]any{"allowed": true}, map[string]any{"allowed": false}, map[string]any{"allowed": false}}
		if diff := cmp.Diff(wantAccess, preflight); diff != "" {
			t.Errorf("default IAM read preflight (-want +got):\n%s", diff)
		}
		if got := execGQL(devActor, `{ accessGrants { nodes { id } } }`, nil); got["errors"] == nil {
			t.Errorf("default team read should not allow listing tenant grants: %v", got)
		}
		save := func(team *string, revision any, grants []any, reason string) map[string]any {
			t.Helper()
			input := map[string]any{"recipientID": recipientID, "expectedRevision": revision, "grants": grants}
			if team != nil {
				input["teamSlug"] = *team
			}
			if reason != "" {
				input["revokeReason"] = reason
			}
			result := run(tadminActor, set, map[string]any{"input": input})["setAccessGrants"].(map[string]any)
			if result["recipient"].(map[string]any)["id"] != recipientID {
				t.Fatalf("unexpected recipient: %v", result["recipient"])
			}
			return result["grants"].(map[string]any)
		}
		read := func(team *string) map[string]any {
			t.Helper()
			vars := map[string]any{"id": recipientID}
			if team != nil {
				vars["team"] = *team
			}
			return run(tadminActor, list, vars)["node"].(map[string]any)["accessGrants"].(map[string]any)
		}

		role := run(tadminActor, create, nil)["createAccessRole"].(map[string]any)["role"].(map[string]any)
		if role["category"] != "CUSTOM" || !cmp.Equal(role["grantScopes"], []any{"TEAM"}) {
			t.Errorf("unexpected custom role metadata: %v", role)
		}
		roles := run(devActor, `{ accessRoles(filter: {teamSlug: "vault-team"}) { nodes { id } } }`, nil)["accessRoles"].(map[string]any)["nodes"].([]any)
		if !slices.ContainsFunc(roles, func(node any) bool { return node.(map[string]any)["id"] == role["id"] }) {
			t.Errorf("default team read did not list the team's custom role: %v", roles)
		}
		vault := new("vault-team")
		existing := read(vault)
		unauthorizedInput := map[string]any{
			"recipientID": recipientID, "teamSlug": *vault, "expectedRevision": existing["revision"],
			"grants": []any{map[string]any{"roleID": role["id"]}},
		}
		if got := execGQL(devActor, set, map[string]any{"input": unauthorizedInput}); !strings.Contains(fmt.Sprint(got["errors"]), "You do not have permission to manage access in this scope.") {
			t.Fatalf("baseline readers must not be able to grant roles: %v", got)
		}
		saved := save(vault, existing["revision"], []any{map[string]any{
			"roleID": role["id"], "expiresAt": deadline.Format(time.RFC3339), "condition": `resource.environment == "dev"`,
		}}, "")
		binding := saved["nodes"].([]any)[0].(map[string]any)
		if binding["recipientID"] != recipientID || binding["managed"] != false ||
			binding["expiresAt"] != deadline.Format(time.RFC3339) {
			t.Errorf("unexpected grant result: %v", binding)
		}
		gotGrants := read(vault)["nodes"].([]any)
		if len(gotGrants) != 1 || gotGrants[0].(map[string]any)["id"] != binding["id"] {
			t.Errorf("unexpected grant list: %v", gotGrants)
		}
		const recipientFields = `recipient {
			__typename
			... on User { id name email }
			... on ServiceAccount { id name }
		}`
		subjectList := `{
			team(slug: "vault-team") {
				accessGrantSubjects {
					nodes { id audience ` + recipientFields + ` grants { nodes { id } } }
				}
			}
		}`
		subjects := run(devActor, subjectList, nil)["team"].(map[string]any)["accessGrantSubjects"].(map[string]any)["nodes"].([]any)
		subjectIndex := slices.IndexFunc(subjects, func(node any) bool {
			recipient, _ := node.(map[string]any)["recipient"].(map[string]any)
			return recipient["id"] == recipientID
		})
		if subjectIndex == -1 || !slices.ContainsFunc(subjects, func(node any) bool {
			subject := node.(map[string]any)
			return subject["audience"] == "TEAM_OWNERS" && subject["recipient"] == nil
		}) {
			t.Fatalf("expected the user and team owners as separate subjects: %v", subjects)
		}
		subject := subjects[subjectIndex].(map[string]any)
		wantUser := map[string]any{"__typename": "User", "id": recipientID, "name": "Dev", "email": devActor.Email}
		if diff := cmp.Diff(wantUser, subject["recipient"]); diff != "" {
			t.Errorf("user recipient (-want +got):\n%s", diff)
		}
		const filteredSubjects = `query($filter: AccessGrantSubjectFilter!, $roleFilter: AccessGrantRoleFacetFilter) {
			team(slug: "vault-team") {
				accessGrantSubjects(filter: $filter, first: 1) {
					nodes { recipient { ... on Node { id } } }
					pageInfo { totalCount }
					facets {
						selectedRole { roleID name count }
						selectedRoles: roles(filter: {selectedOnly: true}, first: 1) {
							nodes { roleID name count }
							pageInfo { totalCount hasNextPage }
						}
						roles(filter: $roleFilter, first: 1) { nodes { roleID name count } }
					}
				}
			}
		}`
		search := func(actor authz.AuthenticatedUser, filter map[string]any, roleSearch string) map[string]any {
			t.Helper()
			result := run(actor, filteredSubjects, map[string]any{
				"filter": filter, "roleFilter": map[string]any{"search": roleSearch},
			})
			return result["team"].(map[string]any)["accessGrantSubjects"].(map[string]any)
		}
		matches := search(devActor, map[string]any{
			"search": strings.ToUpper(devActor.Email), "recipientType": "USER",
			"roleID": role["id"], "managed": false, "conditional": true,
			"expiresBefore": deadline.Format(time.RFC3339),
		}, "JOB EDITOR")
		wantFacet := map[string]any{"roleID": role["id"], "name": role["name"], "count": float64(1)}
		wantMatches := map[string]any{
			"nodes":    []any{map[string]any{"recipient": map[string]any{"id": recipientID}}},
			"pageInfo": map[string]any{"totalCount": float64(1)},
			"facets": map[string]any{
				"selectedRole": wantFacet,
				"selectedRoles": map[string]any{
					"nodes":    []any{wantFacet},
					"pageInfo": map[string]any{"totalCount": float64(1), "hasNextPage": false},
				},
				"roles": map[string]any{"nodes": []any{wantFacet}},
			},
		}
		if diff := cmp.Diff(wantMatches, matches); diff != "" {
			t.Errorf("filtered user recipients and role facets (-want +got):\n%s", diff)
		}
		subjectLookup := `query($id: ID!) {
			node(id: $id) { ... on AccessGrantSubject { ` + recipientFields + ` grants { nodes { id } } } }
		}`
		subjectVars := map[string]any{"id": subject["id"]}
		resolved := run(devActor, subjectLookup, subjectVars)["node"].(map[string]any)
		if diff := cmp.Diff(map[string]any{"nodes": []any{map[string]any{"id": binding["id"]}}}, resolved["grants"]); diff != "" {
			t.Errorf("subject grant lookup (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(resolved["grants"], subject["grants"]); diff != "" {
			t.Errorf("listed and resolved subjects should contain the same grants (-resolved +listed):\n%s", diff)
		}
		if diff := cmp.Diff(wantUser, resolved["recipient"]); diff != "" {
			t.Errorf("recipient on subject node lookup (-want +got):\n%s", diff)
		}
		lookup := `query($id: ID!) { node(id:$id) { id ... on AccessGrant { revokedAt revokeReason } } }`
		if got := run(devActor, lookup, map[string]any{"id": binding["id"]})["node"].(map[string]any)["id"]; got != binding["id"] {
			t.Errorf("default team read did not resolve an active team grant: %v", got)
		}
		updatedDeadline := deadline.Add(time.Minute).Format(time.RFC3339)
		updated := save(vault, saved["revision"], []any{map[string]any{
			"grantID": binding["id"], "roleID": role["id"], "expiresAt": updatedDeadline,
		}}, "")
		same := updated["nodes"].([]any)[0].(map[string]any)
		if same["id"] != binding["id"] || same["expiresAt"] != updatedDeadline || same["condition"] != nil {
			t.Errorf("unexpected updated grant: %v", same)
		}
		save(vault, updated["revision"], []any{}, "")
		revoked := run(tadminActor, lookup, map[string]any{"id": binding["id"]})["node"].(map[string]any)
		if revoked["revokedAt"] == nil || revoked["revokeReason"] != nil {
			t.Errorf("unexpected revocation result without a reason: %v", revoked)
		}
		if got := execGQL(devActor, lookup, map[string]any{"id": binding["id"]}); got["errors"] == nil {
			t.Errorf("default team read should not resolve a revoked grant by ID: %v", got)
		}
		if got := execGQL(devActor, subjectLookup, subjectVars); got["errors"] == nil {
			t.Errorf("subject without active grants should not resolve by ID: %v", got)
		}
		history := `{ accessGrants(filter: {teamSlug: "vault-team", includeHistorical: true}) { nodes { id } } }`
		if got := execGQL(devActor, history, nil); got["errors"] == nil {
			t.Errorf("default team read should not list grant history: %v", got)
		}
		if got := run(tadminActor, history, nil)["accessGrants"].(map[string]any)["nodes"].([]any); !slices.ContainsFunc(got, func(node any) bool {
			return node.(map[string]any)["id"] == binding["id"]
		}) {
			t.Errorf("an explicit reader should still see the revoked grant: %v", got)
		}
		activity := run(tadminActor, `query {
			team(slug: "vault-team") {
				activityLog(filter: { activityTypes: [ACCESS_GRANT_ADDED, ACCESS_GRANT_UPDATED, ACCESS_GRANT_REVOKED] }) {
					nodes { actor message ... on AccessGrantActivityLogEntry { data { recipientIdentity } } }
				}
			}
		}`, nil)["team"].(map[string]any)["activityLog"].(map[string]any)["nodes"].([]any)
		wantActivity := []any{}
		for _, message := range []string{"Revoked the Vault job editor grant for ", "Updated the Vault job editor grant for ", "Granted Vault job editor to "} {
			wantActivity = append(wantActivity, map[string]any{
				"actor": tadminActor.Email, "message": message + devActor.Email,
				"data": map[string]any{"recipientIdentity": devActor.Email},
			})
		}
		if diff := cmp.Diff(wantActivity, activity); diff != "" {
			t.Errorf("grant activity (-want +got):\n%s", diff)
		}

		catalog := run(tadminActor, `query {
			team: accessRoles(filter: {grantScope: TEAM}) {
				nodes { name manualGrantAllowed }
			}
			manual: accessRoles(filter: {grantScope: TEAM, manualOnly: true}) {
				nodes { name }
			}
			tenant: accessRoles(filter: {grantScope: TENANT}) {
				nodes { id name category grantScopes manualGrantAllowed }
			}
		}`, nil)
		findRole := func(group, name string) map[string]any {
			for _, node := range catalog[group].(map[string]any)["nodes"].([]any) {
				if role := node.(map[string]any); role["name"] == name {
					return role
				}
			}
			return nil
		}
		repoRole := "GitHub repository deployment"
		if findRole("team", repoRole)["manualGrantAllowed"] != false || findRole("manual", repoRole) != nil {
			t.Errorf("managed repository role should be visible outside the manual picker: %v", catalog)
		}
		adminRole := "Tenant administrator"
		if !cmp.Equal(findRole("tenant", adminRole)["grantScopes"], []any{"TENANT"}) || findRole("team", adminRole) != nil {
			t.Errorf("tenant administrator should not appear in the team picker: %v", catalog)
		}

		for _, name := range []string{"Team administration", "Team resource editing"} {
			role := findRole("tenant", name)
			if role["category"] != "TEAM_ACCESS" || role["manualGrantAllowed"] != true ||
				!cmp.Equal(role["grantScopes"], []any{"TENANT", "TEAM"}) {
				t.Fatalf("unexpected %s role metadata: %v", name, role)
			}
		}
		tenantExisting := read(nil)
		priorGrants := tenantExisting["nodes"].([]any)
		keep := make([]any, 0, len(priorGrants))
		for _, grant := range priorGrants {
			node := grant.(map[string]any)
			keep = append(keep, map[string]any{"grantID": node["id"], "roleID": node["roleID"]})
		}
		editorID := findRole("tenant", "Team resource editing")["id"]
		tenantSaved := save(nil, tenantExisting["revision"], append(slices.Clone(keep),
			map[string]any{"roleID": editorID},
			map[string]any{"roleID": findRole("tenant", "Job editor")["id"]},
		), "")
		nodes := tenantSaved["nodes"].([]any)
		if len(nodes) != len(keep)+2 {
			t.Fatalf("expected two new grants for one recipient: %v", tenantSaved)
		}
		editorIndex := slices.IndexFunc(nodes, func(node any) bool {
			return node.(map[string]any)["roleID"] == editorID
		})
		if editorIndex < 0 {
			t.Fatalf("tenant resource editing grant not returned: %v", nodes)
		}
		tenantGrant := nodes[editorIndex].(map[string]any)
		if tenantGrant["scope"] != "TENANT" || tenantGrant["teamSlug"] != nil {
			t.Errorf("unexpected tenant resource editing grant: %v", tenantGrant)
		}
		tenantGrants := run(tadminActor, `query {
			accessGrants(filter: {scope: TENANT}) { nodes { id scope } }
		}`, nil)["accessGrants"].(map[string]any)["nodes"].([]any)
		if !slices.ContainsFunc(tenantGrants, func(node any) bool {
			return node.(map[string]any)["id"] == tenantGrant["id"]
		}) {
			t.Errorf("tenant resource editing grant not listed: %v", tenantGrants)
		}

		// The earlier conditional grant cannot read this secret after it was relabelled.
		gvr := schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
		client := func(_ context.Context, env string) (dynamic.NamespaceableResourceInterface, error) {
			return dynamicClients[env].Resource(gvr), nil
		}
		ctx := secret.NewLoaderContext(makeReqCtx(devActor), secretWatcher, client, dynamicClients, []string{"dev", "prod"}, log)
		input := secret.ViewSecretValuesInput{Team: payments, Environment: "dev", Name: "relabelled", Reason: "Verify secret access stays separate"}
		if payload, err := secret.ViewSecretValues(ctx, input); payload != nil || !errors.Is(err, iam.ErrPermissionDenied) {
			t.Errorf("tenant Editor must not confer secret access, payload returned=%v, error=%v", payload != nil, err)
		}
		save(nil, tenantSaved["revision"], keep, "test complete")

		var serviceID uuid.UUID
		if err := pool.QueryRow(baseCtx, `
			INSERT INTO service_accounts (name, description, team_slug)
			VALUES ('vault-agent', 'Vault automation', 'vault-team') RETURNING id
		`).Scan(&serviceID); err != nil {
			t.Fatal(err)
		}
		accountID := (&serviceaccount.ServiceAccount{UUID: serviceID}).ID().String()
		accountActor := &serviceaccount.ServiceAccount{UUID: serviceID, Name: "vault-agent"}
		if got := execGQL(accountActor, `{ accessGrants(filter: {teamSlug: "vault-team"}) { nodes { id } } }`, nil); got["errors"] == nil {
			t.Errorf("service accounts should still need a scoped grant to read team IAM: %v", got)
		}
		if got := execGQL(accountActor, subjectList, nil); got["errors"] == nil {
			t.Errorf("grouping grants should require the same IAM read permission: %v", got)
		}
		readAccount := func(team string) map[string]any {
			t.Helper()
			return run(tadminActor, list, map[string]any{"id": accountID, "team": team})["node"].(map[string]any)["accessGrants"].(map[string]any)
		}
		accountInput := map[string]any{
			"recipientID": accountID, "teamSlug": *vault, "expectedRevision": readAccount(*vault)["revision"],
			"grants": []any{map[string]any{"roleID": role["id"]}},
		}
		accountResult := run(tadminActor, set, map[string]any{"input": accountInput})["setAccessGrants"].(map[string]any)
		if accountResult["recipient"].(map[string]any)["id"] != accountID || len(readAccount(*vault)["nodes"].([]any)) != 1 {
			t.Errorf("service account grant not grouped under its recipient: %v", accountResult)
		}
		accountSubjects := run(tadminActor, subjectList, nil)["team"].(map[string]any)["accessGrantSubjects"].(map[string]any)["nodes"].([]any)
		accountSubjectIndex := slices.IndexFunc(accountSubjects, func(node any) bool {
			recipient, _ := node.(map[string]any)["recipient"].(map[string]any)
			return recipient["id"] == accountID
		})
		if accountSubjectIndex == -1 {
			t.Fatalf("expected a subject for the service account: %v", accountSubjects)
		}
		accountSubject := accountSubjects[accountSubjectIndex].(map[string]any)
		wantAccount := map[string]any{"__typename": "ServiceAccount", "id": accountID, "name": "vault-agent"}
		if diff := cmp.Diff(wantAccount, accountSubject["recipient"]); diff != "" {
			t.Errorf("service account recipient (-want +got):\n%s", diff)
		}
		accountSubjectID := accountSubject["id"]
		gotAccounts := search(tadminActor, map[string]any{"search": "VAULT-AGENT", "recipientType": "SERVICE_ACCOUNT"}, "")
		if diff := cmp.Diff([]any{map[string]any{"recipient": map[string]any{"id": accountID}}}, gotAccounts["nodes"]); diff != "" {
			t.Errorf("filtered service account recipients (-want +got):\n%s", diff)
		}
		multiple := search(tadminActor, map[string]any{
			"recipientTypes": []any{"SERVICE_ACCOUNT", "GROUP"},
			"roleIDs":        []any{role["id"], findRole("tenant", "Team administration")["id"], role["id"]},
		}, "JOB EDITOR")
		if got := multiple["pageInfo"].(map[string]any)["totalCount"]; got != float64(2) {
			t.Errorf("expected a service account and a group matching either selected role, got %v", multiple)
		}
		selectedRoles := multiple["facets"].(map[string]any)["selectedRoles"].(map[string]any)
		if diff := cmp.Diff(map[string]any{"totalCount": float64(2), "hasNextPage": true}, selectedRoles["pageInfo"]); diff != "" {
			t.Errorf("selected roles should paginate independently of the role search, without duplicates (-want +got):\n%s", diff)
		}
		if got := execGQL(accountActor, subjectLookup, map[string]any{"id": accountSubjectID}); got["errors"] == nil {
			t.Errorf("subject node lookups should require the same IAM read permission: %v", got)
		}
		accountInput["teamSlug"] = payments.String()
		accountInput["expectedRevision"] = readAccount(payments.String())["revision"]
		accountInput["grants"] = []any{map[string]any{"roleID": findRole("tenant", "Job editor")["id"]}}
		if got := execGQL(tadminActor, set, map[string]any{"input": accountInput}); !strings.Contains(fmt.Sprint(got["errors"]), "only in its own team") {
			t.Errorf("expected a team-owned service account scope error: %v", got)
		}
	})

	t.Run("changing membership immediately changes inherited access", func(t *testing.T) {
		const email = "legacy-member@example.com"
		var id uuid.UUID
		if err := pool.QueryRow(baseCtx, `
			INSERT INTO users (name, email, external_id) VALUES ('Legacy member', $1, 'ext-legacy-member') RETURNING id
		`, email).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(baseCtx, `INSERT INTO user_roles (user_id, role_name, target_team_slug) VALUES ($1, 'Team owner', $2)`,
			id, payments); err != nil {
			t.Fatal(err)
		}
		if _, err := iam.BackfillFromLegacy(setupCtx, pool); err != nil {
			t.Fatal(err)
		}
		member := iam.UserPrincipal(id, email)
		for _, input := range []iam.GrantBindingInput{
			{Principal: member, RoleID: iam.RoleIDJobWriter, ScopeType: iam.ScopeTeam, TeamSlug: &payments},
			{Principal: member, RoleID: iam.RoleIDJobWriter, ScopeType: iam.ScopeTenant},
		} {
			if _, err := iam.GrantBinding(setupCtx, tadminPrincipal, input); err != nil {
				t.Fatal(err)
			}
		}
		adminCheck, err := iam.TeamTargetCheck(iam.PermissionIAMGrantAdminsManage, payments, iam.TargetKindRoleBinding, payments.String())
		if err != nil {
			t.Fatal(err)
		}
		if err := iam.AuthorizePrincipal(setupCtx, member, adminCheck); err != nil {
			t.Fatalf("roster Owner did not confer grant administration: %v", err)
		}
		legacyActor := authz.ActorFromContext(setupCtx)
		if err := team.SetMembershipType(setupCtx, team.SetTeamMembershipTypeInput{
			UserID: id, UserEmail: email, TeamSlug: payments, MembershipType: team.TeamMembershipTypeMember,
		}, legacyActor); err != nil {
			t.Fatal(err)
		}
		if err := iam.AuthorizePrincipal(setupCtx, member, adminCheck); !errors.Is(err, iam.ErrPermissionDenied) {
			t.Errorf("demoted legacy member retained Owner access: %v", err)
		}
		if report, err := iam.BackfillFromLegacy(setupCtx, pool); err != nil || report.UserBindingsCreated != 0 || report.UserBindingsRevoked != 0 {
			t.Fatalf("legacy role change left changes for backfill to reconcile: report=%+v, err=%v", report, err)
		}
		check, err := iam.TeamTargetCheck(team.PermissionUpdate, payments, team.TargetKindTeam, payments.String())
		if err != nil {
			t.Fatal(err)
		}
		if err := iam.AuthorizePrincipal(setupCtx, member, check); err != nil {
			t.Fatalf("regular membership did not confer team resource editing: %v", err)
		}
		if err := team.RemoveMember(setupCtx, team.RemoveTeamMemberInput{UserID: id, UserEmail: email, TeamSlug: payments},
			legacyActor); err != nil {
			t.Fatal(err)
		}
		if err := iam.AuthorizePrincipal(setupCtx, member, check); !errors.Is(err, iam.ErrPermissionDenied) {
			t.Errorf("removed legacy membership still grants team access: %v", err)
		}
		for _, scope := range []iam.RecipientGrantScope{
			{Principal: member, Scope: iam.ScopeTeam, Team: &payments},
			{Principal: member, Scope: iam.ScopeTenant},
		} {
			grants, err := iam.ListRecipientGrants(setupCtx, tadminPrincipal, scope)
			if err != nil {
				t.Fatal(err)
			}
			if len(grants.Bindings) != 1 || grants.Bindings[0].RoleID != iam.RoleIDJobWriter {
				t.Errorf("expected only the manual grant at %s scope: %v", scope.Scope, grants.Bindings)
			}
		}
		var count int
		if err := pool.QueryRow(baseCtx, `SELECT COUNT(*) FROM activity_log_entries
			WHERE resource_type = 'ACCESS_GRANT' AND team_slug = $1`, payments).Scan(&count); err != nil || count != 0 {
			t.Errorf("roster changes should not log personal grant mutations: count=%d, err=%v", count, err)
		}
	})

	t.Run("audience grant editing and Viewer roster membership", func(t *testing.T) {
		if _, err := pool.Exec(baseCtx, `
			INSERT INTO user_roles (user_id, role_name, target_team_slug)
			VALUES ($1, 'Team owner', 'vault-team'), ($2, 'Team member', 'vault-team')
		`, tadminID, devUserID); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := pool.Exec(baseCtx, `DELETE FROM user_roles WHERE target_team_slug = 'vault-team'`); err != nil {
				t.Error(err)
			}
		})
		run := func(actor authz.AuthenticatedUser, query string, vars map[string]any) map[string]any {
			t.Helper()
			got := execGQL(actor, query, vars)
			if got["errors"] != nil {
				t.Fatalf("GraphQL: %v", got["errors"])
			}
			return got["data"].(map[string]any)
		}
		gvr := schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
		audienceSecret := &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "v1", "kind": "Secret",
				"metadata": map[string]any{"name": "audience-test", "namespace": "vault-team"},
				"type":     "Opaque",
				"data":     map[string]any{"value": "dGVzdA=="},
			},
		}
		kubernetes.SetManagedByConsoleLabel(audienceSecret)
		if _, err := dynamicClients["dev"].Resource(gvr).Namespace("vault-team").Create(baseCtx, audienceSecret, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		if err := wait.PollUntilContextTimeout(baseCtx, 10*time.Millisecond, 5*time.Second, true, func(context.Context) (bool, error) {
			_, err := secretWatcher.Get("dev", "vault-team", "audience-test")
			return err == nil, nil
		}); err != nil {
			t.Fatalf("waiting for secret in the preflight watcher: %v", err)
		}

		const list = `{ accessGrants(filter:{teamSlug:"vault-team", audience:TEAM_MEMBERS}) {
			revision nodes { id audience managed recipientID assignmentSource }
		} }`
		read := func() map[string]any {
			return run(devActor, list, nil)["accessGrants"].(map[string]any)
		}
		initial := read()
		if nodes := initial["nodes"].([]any); len(nodes) != 1 || nodes[0].(map[string]any)["managed"] != true ||
			nodes[0].(map[string]any)["assignmentSource"] != "TEAM_MEMBERSHIP" {
			t.Fatalf("expected the managed team resource editing assignment from membership: %v", initial)
		}
		roles := run(tadminActor, `{ accessRoles(filter:{grantScope:TEAM}) { nodes { id name } } }`, nil)["accessRoles"].(map[string]any)["nodes"].([]any)
		idx := slices.IndexFunc(roles, func(node any) bool { return node.(map[string]any)["name"] == "Secret value viewer" })
		if idx < 0 {
			t.Fatal("Secret value viewer role is missing")
		}
		secretRoleID := roles[idx].(map[string]any)["id"]
		const mutation = `mutation($input:SetAccessGrantsInput!) { setAccessGrants(input:$input) {
			audience recipient { ... on User { id } } grants { revision nodes { audience managed recipientID assignmentSource } }
		} }`
		input := map[string]any{
			"teamSlug": "vault-team", "audience": "TEAM_MEMBERS", "expectedRevision": initial["revision"],
			"grants": []any{map[string]any{"roleID": secretRoleID}},
		}
		saved := run(tadminActor, mutation, map[string]any{"input": input})["setAccessGrants"].(map[string]any)
		if saved["audience"] != "TEAM_MEMBERS" || saved["recipient"] != nil {
			t.Errorf("unexpected recipient for audience grant: %v", saved)
		}
		if nodes := saved["grants"].(map[string]any)["nodes"].([]any); !slices.ContainsFunc(nodes, func(node any) bool {
			grant := node.(map[string]any)
			return grant["assignmentSource"] == "DIRECT" && grant["managed"] == false
		}) {
			t.Errorf("expected the added group assignment to be direct: %v", nodes)
		}
		checkSecret := func(want bool) {
			t.Helper()
			got := run(devActor, `{ viewerAccess(checks:[{permission:"secrets.read_values", teamSlug:"vault-team",
				environmentName:"dev", resourceName:"audience-test"}]) { allowed } }`, nil)["viewerAccess"].([]any)
			if len(got) != 1 || got[0].(map[string]any)["allowed"] != want {
				t.Errorf("expected member cleartext access=%v, got %v", want, got)
			}
			input := secret.ViewSecretValuesInput{
				Team: "vault-team", Environment: "dev", Name: "audience-test", Reason: "Verify audience secret access",
			}
			payload, err := secret.ViewSecretValues(makeReqCtx(devActor), input)
			if (want && (err != nil || payload == nil)) || (!want && (payload != nil || !errors.Is(err, iam.ErrPermissionDenied))) {
				t.Errorf("viewing secret values allowed=%v: payload returned=%v, error=%v", want, payload != nil, err)
			}
		}
		checkSecret(true)
		input["expectedRevision"] = saved["grants"].(map[string]any)["revision"]
		input["grants"] = []any{}
		input["revokeReason"] = "Disable member secret viewing"
		run(tadminActor, mutation, map[string]any{"input": input})
		checkSecret(false)
		const setViewer = `mutation { setTeamMembershipType(input:{teamSlug:"vault-team", userEmail:"dev@example.com", membershipType:VIEWER}) {
			member { membershipType role }
		} }`
		if result := run(tadminActor, setViewer, nil)["setTeamMembershipType"].(map[string]any); !cmp.Equal(result["member"], map[string]any{"membershipType": "VIEWER", "role": "VIEWER"}) {
			t.Errorf("unexpected membership type: %v", result)
		}
		const membership = `{ team(slug:"vault-team") { viewerIsMember member(email:"dev@example.com") { membershipType } } }`
		if result := run(devActor, membership, nil)["team"].(map[string]any); result["viewerIsMember"] != true || result["member"].(map[string]any)["membershipType"] != "VIEWER" {
			t.Errorf("Viewer should still be on the roster: %v", result)
		}
		const sortedMemberships = `{ team(slug:"vault-team") {
			current: members(orderBy:{field:MEMBERSHIP_TYPE, direction:ASC}) { nodes { membershipType } }
			legacy: members(orderBy:{field:ROLE, direction:ASC}) { nodes { membershipType } }
		} }`
		want := []any{map[string]any{"membershipType": "OWNER"}, map[string]any{"membershipType": "VIEWER"}}
		sorted := run(devActor, sortedMemberships, nil)["team"].(map[string]any)
		for _, field := range []string{"current", "legacy"} {
			if diff := cmp.Diff(want, sorted[field].(map[string]any)["nodes"]); diff != "" {
				t.Errorf("%s membership ordering (-want +got):\n%s", field, diff)
			}
		}
		const legacy = `mutation($role: TeamMemberRole!) {
			setTeamMemberRole(input: {teamSlug:"vault-team", userEmail:"dev@example.com", role:$role}) {
				member { role }
			}
		}`
		if result := run(tadminActor, legacy, map[string]any{"role": "MEMBER"})["setTeamMemberRole"].(map[string]any); result["member"].(map[string]any)["role"] != "MEMBER" {
			t.Errorf("legacy clients should still be able to change membership type: %v", result)
		}
		const add = `mutation($input: AddTeamMemberInput!) {
			addTeamMember(input:$input) { member { membershipType } }
		}`
		inputWithoutType := map[string]any{"teamSlug": "vault-team", "userEmail": "dev@example.com"}
		for _, input := range []map[string]any{
			inputWithoutType,
			{"teamSlug": "vault-team", "userEmail": "dev@example.com", "membershipType": "VIEWER", "role": "OWNER"},
		} {
			if result := execGQL(tadminActor, add, map[string]any{"input": input}); !strings.Contains(fmt.Sprint(result["errors"]), "Supply one membership type.") {
				t.Errorf("expected ambiguous membership input to be rejected: %v", result)
			}
		}
	})

	t.Run("scoped Postgres connector", func(t *testing.T) {
		var ownerID uuid.UUID
		if err := pool.QueryRow(baseCtx, `
			INSERT INTO users (name, email, external_id) VALUES ('Database owner', 'db-owner@example.com', 'ext-db-owner')
			RETURNING id
		`).Scan(&ownerID); err != nil {
			t.Fatal(err)
		}
		owner := iam.UserPrincipal(ownerID, "db-owner@example.com")
		if _, err := iam.GrantBinding(setupCtx, tadminPrincipal, iam.GrantBindingInput{
			Principal: owner, ScopeType: iam.ScopeTeam, TeamSlug: &payments, RoleID: iam.RoleIDTeamOwner,
		}); err != nil {
			t.Fatal(err)
		}
		role, err := iam.CreateRole(setupCtx, tadminPrincipal, iam.CreateRoleInput{
			OwnerScope: iam.RoleOwnerTeam, OwnerTeamSlug: &payments, Name: "Postgres connector",
			Permissions: []iam.Permission{naisp.PermissionAccessGrant},
		})
		if err != nil {
			t.Fatal(err)
		}
		condition := `resource.environment == "dev" && resource.name == "orders"`
		for _, principal := range []iam.Principal{devPrincipal, tadminPrincipal} {
			if _, err := iam.GrantBinding(setupCtx, owner, iam.GrantBindingInput{
				Principal: principal, ScopeType: iam.ScopeTeam, TeamSlug: &payments,
				RoleID: role.ID, ConditionCEL: &condition, ExpiresAt: &deadline,
			}); err != nil {
				t.Fatal(err)
			}
		}

		objects := []struct {
			gvr schema.GroupVersionResource
			obj map[string]any
		}{
			{schema.GroupVersionResource{Group: "nais.io", Version: "v1", Resource: "postgres"}, map[string]any{
				"apiVersion": "nais.io/v1", "kind": "Postgres",
				"metadata": map[string]any{"name": "orders", "namespace": "payments", "generation": int64(1)},
				"spec":     map[string]any{"majorVersion": "18"},
				"status": map[string]any{
					"clusterName": "pg-orders", "observedGeneration": int64(1), "reconcilePhase": "Completed",
					"conditions": []any{map[string]any{
						"type": "cluster.postgresql.cnpg.io/ObservedState", "status": "True",
						"message": "Cluster is in phase: Cluster in healthy state",
					}},
				},
			}},
			{schema.GroupVersionResource{Group: "postgresql.cnpg.io", Version: "v1", Resource: "clusters"}, map[string]any{
				"apiVersion": "postgresql.cnpg.io/v1", "kind": "Cluster",
				"metadata": map[string]any{"name": "pg-orders", "namespace": "payments"},
				"status":   map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "True"}}},
			}},
		}
		for _, item := range objects {
			if _, err := dynamicClients["dev"].Resource(item.gvr).Namespace(payments.String()).Create(
				baseCtx, &unstructured.Unstructured{Object: item.obj}, metav1.CreateOptions{},
			); err != nil {
				t.Fatal(err)
			}
		}

		create := `mutation($name: String!) { createPostgresAccess(input: {
			postgres: $name, teamSlug: "payments", environmentName: "dev",
			accessLevel: READ, reason: "Test a scoped database connection"
		}) { name expiresAt } }`
		orders := map[string]any{"name": "orders"}
		if got := execGQL(devActor, create, map[string]any{"name": "another-db"}); !strings.Contains(fmt.Sprint(got["errors"]), "postgres.access.grant") {
			t.Fatalf("condition did not restrict the database: %v", got)
		}
		labelCondition := `resource.name == "label-dependent" && !("protected" in resource.labels)`
		if _, err := iam.GrantBinding(setupCtx, owner, iam.GrantBindingInput{
			Principal: devPrincipal, ScopeType: iam.ScopeTeam, TeamSlug: &payments,
			RoleID: role.ID, ConditionCEL: &labelCondition, ExpiresAt: &deadline,
		}); err != nil {
			t.Fatal(err)
		}
		if got := execGQL(devActor, create, map[string]any{"name": "label-dependent"}); !strings.Contains(fmt.Sprint(got["errors"]), "postgres.access.grant") {
			t.Fatalf("missing database labels were treated as known: %v", got)
		}
		result := execGQL(devActor, create, orders)
		if result["errors"] != nil {
			t.Fatalf("connector could not request personal access without team membership: %v", result)
		}
		access := result["data"].(map[string]any)["createPostgresAccess"].(map[string]any)
		id := (&naisp.PostgresAccess{TeamSlug: payments, EnvironmentName: "dev", Name: access["name"].(string)}).ID().String()
		query := `query($id: ID!) {
			node(id: $id) { ... on PostgresAccess { name state connection { relayEndpoint } } }
		}`
		vars := map[string]any{"id": id}
		got := execGQL(devActor, query, vars)
		if got["errors"] != nil {
			t.Fatalf("connector could not poll its own access: %v", got)
		}
		if want := map[string]any{"name": access["name"], "state": "PENDING", "connection": nil}; !cmp.Equal(got["data"].(map[string]any)["node"], want) {
			t.Errorf("unexpected access status: %v", got)
		}
		if got := execGQL(tadminActor, query, vars); !strings.Contains(fmt.Sprint(got["errors"]), "not authorized") {
			t.Errorf("another connector could read connection details for this access: %v", got)
		}
		before := currentNow
		currentNow = deadline
		got = execGQL(devActor, query, vars)
		currentNow = before
		if !strings.Contains(fmt.Sprint(got["errors"]), "Resource not found") {
			t.Errorf("expired grant could still resolve the access: %v", got)
		}
	})

	checkoutApp, err := application.Get(makeReqCtx(devActor), payments, "dev", "checkout")
	if err != nil {
		t.Fatal(err)
	}
	checkoutID := checkoutApp.ID().String()

	t.Run("explicit direct-grant preflight excludes inherited grants", func(t *testing.T) {
		query := `query($id:ID!) {
			viewerAccess(checks:[
				{permission:"applications.update",targetID:$id},
				{permission:"applications.update",targetID:$id,requireDirectTeamGrant:true}
			]) { allowed }
		}`
		for _, test := range []struct {
			actor        authz.AuthenticatedUser
			directAllows bool
		}{
			{tadminActor, false},
			{devActor, true},
		} {
			result := execGQL(test.actor, query, map[string]any{"id": checkoutID})
			if result["errors"] != nil {
				t.Fatalf("unexpected GraphQL errors: %v", result["errors"])
			}
			items := result["data"].(map[string]any)["viewerAccess"].([]any)
			if items[0].(map[string]any)["allowed"] != true || items[1].(map[string]any)["allowed"] != test.directAllows {
				t.Errorf("unexpected direct-grant preflight results for %s: %v", test.actor.Identity(), items)
			}
		}
	})

	// Construct real vs fake WebhookSubscription Node IDs ("WHS_<base58>").
	realWebhookIdent := (ident.Ident{Type: "WHS", ID: realWebhookUUID.String()}).String()
	fakeWebhookIdent := (ident.Ident{Type: "WHS", ID: uuid.NewString()}).String()

	// Build a Console-sized batch (25 checks) covering existing targetID, incomplete creates, empty labels, matching labels, prod, and hidden targets!
	checks := []map[string]any{
		// 0: Existing checkout Application update by targetID -> ALLOWED (server resolves priority=high!)
		{"permission": "applications.update", "targetID": checkoutID},
		// 1: Existing checkout Application update attempting to relabel to priority=low -> DENIED!
		{"permission": "applications.update", "targetID": checkoutID, "proposedLabels": []map[string]any{{"key": "priority", "value": "low"}}},
		// 2: Prospective create omitting environmentName -> UNRESOLVED_ATTRIBUTES!
		{"permission": "applications.create", "teamSlug": "payments"},
		// 3: Prospective create omitting proposedLabels when grant depends on labels -> UNRESOLVED_ATTRIBUTES!
		{"permission": "applications.create", "teamSlug": "payments", "environmentName": "dev", "resourceName": "prospective"},
		// 4: Prospective create with explicit empty proposedLabels [] -> DENIED!
		{"permission": "applications.create", "teamSlug": "payments", "environmentName": "dev", "resourceName": "prospective", "proposedLabels": []map[string]any{}},
		// 5: Prospective create with matching priority=high in dev -> ALLOWED!
		{"permission": "applications.create", "teamSlug": "payments", "environmentName": "dev", "resourceName": "prospective", "proposedLabels": []map[string]any{{"key": "priority", "value": "high"}}},
		// 6: Prospective create with matching priority=high in prod -> DENIED!
		{"permission": "applications.create", "teamSlug": "payments", "environmentName": "prod", "resourceName": "prospective", "proposedLabels": []map[string]any{{"key": "priority", "value": "high"}}},
		// 7 & 8: Hidden existing webhook vs non-existent webhook -> identical DENIED (no existence leak)!
		{"permission": "webhooks.update", "targetID": realWebhookIdent},
		{"permission": "webhooks.update", "targetID": fakeWebhookIdent},
		{"permission": "applications.create", "teamSlug": "payments", "environmentName": "dev", "proposedLabels": []map[string]any{{"key": "priority", "value": "high"}}},
		{"permission": "applications.restart", "teamSlug": "payments", "environmentName": "dev", "resourceName": "checkout", "proposedLabels": []map[string]any{}},
		{"permission": "applications.restart", "teamSlug": "payments", "environmentName": "dev", "resourceName": "missing", "proposedLabels": []map[string]any{{"key": "priority", "value": "high"}}},
	}
	// Pad to a 25-item Console page render batch.
	for range 25 - len(checks) {
		checks = append(checks, map[string]any{
			"permission": "applications.restart",
			"targetID":   checkoutID,
		})
	}

	resp := execGQL(devActor, `
		query Preflight($checks: [ViewerAccessCheckInput!]!) {
			viewerAccess(checks: $checks) {
				permission
				allowed
				decision
			}
		}
	`, map[string]any{"checks": checks})

	if errs, hasErrs := resp["errors"]; hasErrs && errs != nil {
		t.Fatalf("unexpected GraphQL errors in preflight: %+v", errs)
	}

	rawItems := resp["data"].(map[string]any)["viewerAccess"].([]any)
	if len(rawItems) != 25 {
		t.Fatalf("expected 25 preflight results, got %d", len(rawItems))
	}

	got := make([]iam.ViewerAccessStatus, 12)
	for i := range got {
		m := rawItems[i].(map[string]any)
		got[i] = iam.ViewerAccessStatus{
			Permission: m["permission"].(string),
			Allowed:    m["allowed"].(bool),
			Decision:   iam.ViewerAccessDecision(m["decision"].(string)),
		}
	}

	want := []iam.ViewerAccessStatus{
		{Permission: "applications.update", Allowed: true, Decision: iam.ViewerAccessDecisionAllowed},
		{Permission: "applications.update", Allowed: false, Decision: iam.ViewerAccessDecisionDenied},
		{Permission: "applications.create", Allowed: false, Decision: iam.ViewerAccessDecisionUnresolvedAttributes},
		{Permission: "applications.create", Allowed: false, Decision: iam.ViewerAccessDecisionUnresolvedAttributes},
		{Permission: "applications.create", Allowed: false, Decision: iam.ViewerAccessDecisionDenied},
		{Permission: "applications.create", Allowed: true, Decision: iam.ViewerAccessDecisionAllowed},
		{Permission: "applications.create", Allowed: false, Decision: iam.ViewerAccessDecisionDenied},
		{Permission: "webhooks.update", Allowed: false, Decision: iam.ViewerAccessDecisionDenied},
		{Permission: "webhooks.update", Allowed: false, Decision: iam.ViewerAccessDecisionDenied},
		{Permission: "applications.create", Allowed: false, Decision: iam.ViewerAccessDecisionUnresolvedAttributes},
		{Permission: "applications.restart", Allowed: true, Decision: iam.ViewerAccessDecisionAllowed},
		{Permission: "applications.restart", Allowed: false, Decision: iam.ViewerAccessDecisionDenied},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("preflight batch mismatch (-want +got):\n%s", diff)
	}

	updateApplication := `mutation Update($input: UpdateApplicationInput!) {
		updateApplication(input: $input) { application { name } }
	}`
	for _, tt := range []struct {
		team, wantError string
	}{
		{"payments", "Resource not found"},
		{"vault-team", `you are missing the "applications.update" permission`},
	} {
		result := execGQL(devActor, updateApplication, map[string]any{
			"input": map[string]any{
				"name":            "missing",
				"teamSlug":        tt.team,
				"environmentName": "dev",
			},
		})
		errs, _ := result["errors"].([]any)
		if len(errs) != 1 || !strings.Contains(errs[0].(map[string]any)["message"].(string), tt.wantError) {
			t.Errorf("update missing in %s: expected %q, got %+v", tt.team, tt.wantError, result)
		}
	}

	applicationResource := dynamicClients["dev"].Resource(appGVR).Namespace("payments")
	_, err = applicationResource.Create(baseCtx, &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "nais.io/v1alpha1",
			"kind":       "Application",
			"metadata": map[string]any{
				"name": "external-image", "namespace": "payments", "labels": map[string]any{"priority": "high"},
			},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	imageResource := dynamicClients["dev"].Resource(schema.GroupVersionResource{
		Group: "nais.io", Version: "v1", Resource: "images",
	}).Namespace("payments")
	_, err = imageResource.Create(baseCtx, &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "nais.io/v1",
			"kind":       "Image",
			"metadata": map[string]any{
				"name": "external-image", "namespace": "payments", "labels": map[string]any{"priority": "low"},
			},
			"spec": map[string]any{"image": "example.com/image:v1"},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for range 50 {
		if _, err := appWatcher.Get("dev", "payments", "external-image"); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	linkedImageInput := map[string]any{
		"name":            "external-image",
		"teamSlug":        "payments",
		"environmentName": "dev",
		"image":           "example.com/image:v2",
	}
	imageUpdate := execGQL(devActor, updateApplication, map[string]any{"input": linkedImageInput})
	if imageUpdate["errors"] != nil {
		t.Fatalf("applications.update should authorize updating the linked Image, got %+v", imageUpdate)
	}
	assertLinkedImage := func(want string) {
		t.Helper()
		live, err := imageResource.Get(baseCtx, "external-image", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if value, _, err := unstructured.NestedString(live.Object, "spec", "image"); err != nil || value != want {
			t.Errorf("linked Image spec.image = %q (err: %v), want %q", value, err, want)
		}
	}
	assertLinkedImage("example.com/image:v2")

	// Expire grant between preflight render (allowed=true above!) and mutation submit:
	// Mutation MUST re-verify at execution time, deny, and leave Kubernetes state unchanged!
	currentNow = deadline
	linkedImageInput["image"] = "example.com/image:v3"
	imageDenied := execGQL(devActor, updateApplication, map[string]any{"input": linkedImageInput})
	imageErrors, _ := imageDenied["errors"].([]any)
	if len(imageErrors) != 1 || !strings.Contains(imageErrors[0].(map[string]any)["message"].(string), string(application.PermissionUpdate)) {
		t.Fatalf("expected expired applications.update to deny the linked Image update, got %+v", imageDenied)
	}
	assertLinkedImage("example.com/image:v2")

	mutResp := execGQL(devActor, `
		mutation UpdateCheckout($input: UpdateApplicationInput!) {
			updateApplication(input: $input) {
				application {
					name
				}
			}
		}
	`, map[string]any{
		"input": map[string]any{
			"name":            "checkout",
			"teamSlug":        "payments",
			"environmentName": "dev",
			"image":           "ghcr.io/nais/checkout:compromised",
		},
	})

	if mutResp["errors"] == nil {
		t.Fatalf("expected mutation after grant expiry to be denied, got %+v", mutResp)
	}

	liveObj, err := dynamicClients["dev"].Resource(appGVR).Namespace("payments").Get(baseCtx, "checkout", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	specImage, _, _ := unstructured.NestedString(liveObj.Object, "spec", "image")
	if specImage != "ghcr.io/nais/checkout:v1" {
		t.Errorf("denied mutation modified Kubernetes object: spec.image = %q, want v1", specImage)
	}
}
