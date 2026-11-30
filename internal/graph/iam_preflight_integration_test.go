//go:build integration_test

package graph_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/team"
	hookdfake "github.com/nais/api/internal/thirdparty/hookd/fake"
	"github.com/nais/api/internal/user"
	"github.com/nais/api/internal/usersync"
	"github.com/nais/api/internal/workload"
	"github.com/nais/api/internal/workload/application"
	"github.com/nais/api/internal/workload/secret"
	"github.com/pressly/goose/v3"
	"github.com/sirupsen/logrus"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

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
	mode := iam.ModeEnforce
	hookd := hookdfake.New()

	makeReqCtx := func(actor authz.AuthenticatedUser) context.Context {
		ctx := baseCtx
		ctx = database.NewLoaderContext(ctx, pool)
		ctx = activitylog.NewLoaderContext(ctx, pool)
		ctx = user.NewLoaderContext(ctx, pool)
		ctx = team.NewLoaderContext(ctx, pool, nil)
		ctx = authz.NewLoaderContext(ctx, pool)
		ctx = deployment.NewLoaderContext(ctx, pool, hookd)
		ctx = usersync.NewLoaderContext(ctx, pool)
		ctx = webhook.NewLoaderContext(ctx, pool, nil)
		ctx = application.NewLoaderContext(ctx, appWatcher, nil, nil, log)
		ctx = secret.NewLoaderContext(ctx, secretWatcher, secret.CreatorFromClients(dynamicClients), dynamicClients, []string{"dev", "prod"}, log)
		ctx = iam.NewContext(
			ctx,
			pool,
			iam.WithClock(func() time.Time { return currentNow }),
			iam.WithEnforcementMode(mode),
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

	gqlSrv, err := graph.NewHandler(gengql.Config{Resolvers: &graph.Resolver{}}, log)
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
		mode = iam.ModeShadow
		if got := execGQL(devActor, rotate, nil); got["errors"] == nil {
			t.Errorf("legacy authorization should still deny rotation in shadow: %v", got)
		}
		mode = iam.ModeEnforce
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
			teamSlug: "vault-team", name: "Job editor", description: "Limited access", permissions: ["jobs.update"]
		}) { role { id permissions } } }`
		grant := `mutation($role: ID!, $recipient: ID!, $deadline: Time!) { grantAccessRole(input: {
			roleID: $role, recipientID: $recipient, teamSlug: "vault-team",
			condition: "resource.environment == \"dev\"", expiresAt: $deadline
		}) { grant { id recipientID expiresAt grantedPermissions managed } } }`
		list := `query { accessGrants(filter:{teamSlug:"vault-team"}, first:1) { nodes { id } pageInfo { totalCount } } }`
		if got := execGQL(devActor, list, nil); got["errors"] == nil {
			t.Fatalf("caller without binding read can list grants: %v", got)
		}

		mode = iam.ModeShadow
		if got := execGQL(tadminActor, create, nil); got["errors"] == nil {
			t.Fatalf("access writes must be unavailable in shadow mode: %v", got)
		}
		shadow := run(devActor, `query { viewerAccess(checks:[{permission:"applications.create",teamSlug:"payments"}]) {
			decision preview
		} }`, nil)
		if got := shadow["viewerAccess"].([]any)[0].(map[string]any); got["preview"] != true {
			t.Errorf("expected shadow result to be marked preview, got %v", got)
		}
		mode = iam.ModeEnforce

		role := run(tadminActor, create, nil)["createAccessRole"].(map[string]any)["role"].(map[string]any)
		binding := run(tadminActor, grant, map[string]any{
			"role": role["id"], "recipient": devActor.ID().String(), "deadline": deadline.Format(time.RFC3339),
		})["grantAccessRole"].(map[string]any)["grant"].(map[string]any)
		if binding["recipientID"] != devActor.ID().String() || binding["managed"] != false ||
			binding["expiresAt"] != deadline.Format(time.RFC3339) {
			t.Errorf("unexpected grant result: %v", binding)
		}
		gotGrants := run(tadminActor, list, nil)["accessGrants"].(map[string]any)["nodes"].([]any)
		if len(gotGrants) != 1 || gotGrants[0].(map[string]any)["id"] != binding["id"] {
			t.Errorf("unexpected grant list: %v", gotGrants)
		}
		lookup := `query($id: ID!) { node(id:$id) { id ... on AccessGrant { grantedPermissions } } }`
		if got := execGQL(devActor, lookup, map[string]any{"id": binding["id"]}); got["errors"] == nil {
			t.Errorf("caller without binding read resolved a private grant by ID: %v", got)
		}
		run(tadminActor, lookup, map[string]any{"id": binding["id"]})
		renew := `mutation($id: ID!, $deadline: Time!) { renewAccessGrant(input:{grantID:$id,expiresAt:$deadline}) {
			grant { id expiresAt condition }
		} }`
		renewedDeadline := deadline.Add(time.Minute).Format(time.RFC3339)
		renewed := run(tadminActor, renew, map[string]any{"id": binding["id"], "deadline": renewedDeadline})["renewAccessGrant"].(map[string]any)["grant"].(map[string]any)
		if renewed["id"] != binding["id"] || renewed["expiresAt"] != renewedDeadline || renewed["condition"] != nil {
			t.Errorf("unexpected renewal result: %v", renewed)
		}
		revoke := `mutation($id: ID!) { revokeAccessGrant(input:{grantID:$id,reason:"test complete"}) {
			grant { revokedAt revokeReason }
		} }`
		revoked := run(tadminActor, revoke, map[string]any{"id": binding["id"]})["revokeAccessGrant"].(map[string]any)["grant"].(map[string]any)
		if revoked["revokedAt"] == nil || revoked["revokeReason"] != "test complete" {
			t.Errorf("unexpected revocation result: %v", revoked)
		}
	})

	checkoutApp, err := application.Get(makeReqCtx(devActor), payments, "dev", "checkout")
	if err != nil {
		t.Fatal(err)
	}
	checkoutID := checkoutApp.ID().String()

	t.Run("resource apply requires a direct team grant", func(t *testing.T) {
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
		{"permission": workload.PermissionImageUpdate, "targetID": checkoutID},
		{"permission": "applications.create", "teamSlug": "payments", "environmentName": "dev", "proposedLabels": []map[string]any{{"key": "priority", "value": "high"}}},
	}
	// Pad to a 25-item Console page render batch.
	for range 14 {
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
				preview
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

	got := make([]iam.ViewerAccessStatus, 11)
	for i := range got {
		m := rawItems[i].(map[string]any)
		got[i] = iam.ViewerAccessStatus{
			Permission: m["permission"].(string),
			Allowed:    m["allowed"].(bool),
			Decision:   iam.ViewerAccessDecision(m["decision"].(string)),
			Preview:    m["preview"].(bool),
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
		{Permission: string(workload.PermissionImageUpdate), Allowed: false, Decision: iam.ViewerAccessDecisionDenied},
		{Permission: "applications.create", Allowed: false, Decision: iam.ViewerAccessDecisionUnresolvedAttributes},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("preflight batch mismatch (-want +got):\n%s", diff)
	}

	missingUpdate := `mutation UpdateMissing($input: UpdateApplicationInput!) {
		updateApplication(input: $input) { application { name } }
	}`
	for _, tt := range []struct {
		team, wantError string
	}{
		{"payments", "Resource not found"},
		{"vault-team", `you are missing the "applications.update" permission`},
	} {
		result := execGQL(devActor, missingUpdate, map[string]any{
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
	imageDenied := execGQL(devActor, missingUpdate, map[string]any{
		"input": map[string]any{
			"name":            "external-image",
			"teamSlug":        "payments",
			"environmentName": "dev",
			"image":           "example.com/image:v2",
			"replicas":        map[string]int{"min": 2, "max": 3},
		},
	})
	imageErrors, _ := imageDenied["errors"].([]any)
	if len(imageErrors) != 1 || !strings.Contains(imageErrors[0].(map[string]any)["message"].(string), string(workload.PermissionImageUpdate)) {
		t.Fatalf("expected Image authorization error, got %+v", imageDenied)
	}
	liveApp, err := applicationResource.Get(baseCtx, "external-image", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if replicas, found, err := unstructured.NestedFieldNoCopy(liveApp.Object, "spec", "replicas"); err != nil || found {
		t.Errorf("denied Image update changed Application replicas: %v (err: %v)", replicas, err)
	}

	// Expire grant between preflight render (allowed=true above!) and mutation submit:
	// Mutation MUST re-verify at execution time, deny, and leave Kubernetes state unchanged!
	currentNow = deadline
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
