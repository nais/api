//go:build integration_test

package iam_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/apply"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/graph/model"
	"github.com/nais/api/internal/kubernetes"
	"github.com/nais/api/internal/kubernetes/fake"
	"github.com/nais/api/internal/kubernetes/watcher"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/team"
	"github.com/nais/api/internal/user"
	"github.com/nais/api/internal/workload/application"
	"github.com/nais/api/internal/workload/secret"
	"github.com/sirupsen/logrus"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestVerticalSliceEndToEndRESTAndGraphQL(t *testing.T) {
	baseCtx, pool := startIAMTestDatabase(t)

	log := logrus.New()
	log.SetOutput(io.Discard)

	payments := slug.Slug("payments")
	billing := slug.Slug("billing")
	tadminID := seedTeamAndUser(t, baseCtx, pool, payments, "tadmin@example.com")
	_ = seedTeamAndUser(t, baseCtx, pool, billing, "billing@example.com")
	devWriterID := seedTeamAndUser(t, baseCtx, pool, "", "devwriter@example.com")
	labelWriterID := seedTeamAndUser(t, baseCtx, pool, "", "labelwriter@example.com")

	tadmin := iam.UserPrincipal(tadminID, "tadmin@example.com")
	devWriter := iam.UserPrincipal(devWriterID, "devwriter@example.com")
	labelWriter := iam.UserPrincipal(labelWriterID, "labelwriter@example.com")

	devWriterActor := &user.User{UUID: devWriterID, Email: "devwriter@example.com"}
	labelWriterActor := &user.User{UUID: labelWriterID, Email: "labelwriter@example.com"}
	tadminActor := &user.User{UUID: tadminID, Email: "tadmin@example.com", Admin: true}

	t0 := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	deadline := t0.Add(time.Hour)
	currentNow := t0

	watcherCtx, cancelWatchers := context.WithCancel(context.Background())
	t.Cleanup(cancelWatchers)

	scheme, err := kubernetes.NewScheme()
	if err != nil {
		t.Fatalf("kubernetes.NewScheme: %v", err)
	}
	mgr, err := watcher.NewManager(
		scheme,
		kubernetes.ClusterConfigMap{"dev": nil, "prod": nil},
		log,
		watcher.WithClientCreator(fake.Clients(nil)),
	)
	if err != nil {
		t.Fatalf("watcher.NewManager: %v", err)
	}
	appWatcher := application.NewWatcher(watcherCtx, mgr)
	secretWatcher := secret.NewWatcher(watcherCtx, mgr)
	dynamicClients := mgr.GetDynamicClients()
	if !mgr.WaitForReady(watcherCtx) {
		t.Fatal("watchers failed to sync")
	}

	makeCtx := func(actorUser authz.AuthenticatedUser) context.Context {
		ctx := baseCtx
		ctx = activitylog.NewLoaderContext(ctx, pool)
		ctx = user.NewLoaderContext(ctx, pool)
		ctx = team.NewLoaderContext(ctx, pool, nil)
		ctx = authz.NewLoaderContext(ctx, pool)
		ctx = application.NewLoaderContext(ctx, appWatcher, nil, nil, log)
		ctx = secret.NewLoaderContext(ctx, secretWatcher, secret.CreatorFromClients(dynamicClients), dynamicClients, []string{"dev", "prod"}, log)
		ctx = iam.NewContext(
			ctx,
			pool,
			iam.WithClock(func() time.Time { return currentNow }),
			iam.WithTeamGroupResolver(team.ListGoogleGroupByTeamSlugs),
		)
		ctx = authz.ContextWithActor(ctx, actorUser, nil)
		return ctx
	}

	setupCtx := makeCtx(tadminActor)
	if _, err := iam.BootstrapTenantAdmin(setupCtx, tadminID, "vertical slice test"); err != nil {
		t.Fatalf("BootstrapTenantAdmin: %v", err)
	}

	// Grant devWriter Application writer on payments in dev until deadline.
	devCond := `resource.environment == "dev"`
	if _, err := iam.GrantBinding(setupCtx, tadmin, iam.GrantBindingInput{
		Principal:    devWriter,
		RoleID:       iam.RoleIDApplicationWriter,
		ScopeType:    iam.ScopeTeam,
		TeamSlug:     &payments,
		ConditionCEL: &devCond,
		ExpiresAt:    &deadline,
	}); err != nil {
		t.Fatalf("grant devWriter: %v", err)
	}

	// Grant labelWriter Secret writer on payments in dev requiring priority=high.
	labelCond := `resource.environment == "dev" && "priority" in resource.labels && resource.labels["priority"] == "high"`
	if _, err := iam.GrantBinding(setupCtx, tadmin, iam.GrantBindingInput{
		Principal:    labelWriter,
		RoleID:       iam.RoleIDSecretWriter,
		ScopeType:    iam.ScopeTeam,
		TeamSlug:     &payments,
		ConditionCEL: &labelCond,
	}); err != nil {
		t.Fatalf("grant labelWriter: %v", err)
	}

	// Build real REST /apply router using dynamicClients.
	applyRouter := chi.NewRouter()
	applyHandler := apply.NewHandler(func(env string, _ slug.Slug) (dynamic.Interface, error) {
		return dynamicClients[env], nil
	}, log)
	applyRouter.Post("/api/v1/teams/{teamSlug}/environments/{environment}/apply", applyHandler.ServeHTTP)

	postApply := func(actor authz.AuthenticatedUser, urlPath string, body string) (*httptest.ResponseRecorder, apply.Response) {
		req := httptest.NewRequest(http.MethodPost, urlPath, bytes.NewBufferString(body)).WithContext(makeCtx(actor))
		rec := httptest.NewRecorder()
		applyRouter.ServeHTTP(rec, req)
		var resp apply.Response
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return rec, resp
	}

	t.Run("shared permission applies only ordinary resources", func(t *testing.T) {
		deployerID := seedTeamAndUser(t, baseCtx, pool, "", "deployer@example.com")
		deployer := &user.User{UUID: deployerID, Email: "deployer@example.com"}
		role, err := iam.CreateRole(setupCtx, tadmin, iam.CreateRoleInput{
			OwnerScope: iam.RoleOwnerTeam, OwnerTeamSlug: &payments, Name: "Manifest deployer",
			Permissions: []iam.Permission{iam.PermissionKubernetesResourcesApply},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := iam.GrantBinding(setupCtx, tadmin, iam.GrantBindingInput{
			Principal: iam.UserPrincipal(deployerID, deployer.Email), RoleID: role.ID,
			ScopeType: iam.ScopeTeam, TeamSlug: &payments, ConditionCEL: &devCond,
		}); err != nil {
			t.Fatal(err)
		}

		payload := `{"resources":[
			{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"deployer-config"},"data":{"key":"value"}},
			{"apiVersion":"v1","kind":"Secret","metadata":{"name":"deployer-secret"}}
		]}`
		path := "/api/v1/teams/payments/environments/dev/apply"
		for _, want := range []string{apply.StatusCreated, apply.StatusApplied} {
			rec, resp := postApply(deployer, path, payload)
			if rec.Code != http.StatusOK || len(resp.Results) != 2 ||
				resp.Results[0].Status != want || resp.Results[1].Status != apply.StatusError ||
				!strings.Contains(resp.Results[1].Error, string(secret.PermissionCreate)) {
				t.Fatalf("expected %s and denied Secret: got %d %s", want, rec.Code, rec.Body.String())
			}
		}
		secrets := dynamicClients["dev"].Resource(schema.GroupVersionResource{Version: "v1", Resource: "secrets"}).Namespace("payments")
		if _, err := secrets.Get(baseCtx, "deployer-secret", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Fatalf("expected denied Secret to be absent, got %v", err)
		}
	})

	// 1. Mixed REST /apply in payments/dev: Application MUST succeed, Secret MUST be denied and NOT written!
	mixedPayload := `{
		"resources": [
			{
				"apiVersion": "nais.io/v1alpha1",
				"kind": "Application",
				"metadata": {"name": "checkout", "namespace": "payments"},
				"spec": {"image": "ghcr.io/nais/checkout:v1"}
			},
			{
				"apiVersion": "v1",
				"kind": "Secret",
				"metadata": {"name": "forbidden-secret", "namespace": "payments"},
				"stringData": {"API_KEY": "topsecret"}
			}
		]
	}`
	rec, applyResp := postApply(devWriterActor, "/api/v1/teams/payments/environments/dev/apply", mixedPayload)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on mixed apply, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(applyResp.Results) != 2 {
		t.Fatalf("expected 2 results, got %+v", applyResp.Results)
	}
	if applyResp.Results[0].Status != apply.StatusCreated {
		t.Errorf("expected Application created, got %+v", applyResp.Results[0])
	}
	if applyResp.Results[1].Status != apply.StatusError {
		t.Errorf("expected Secret denied with StatusError, got %+v", applyResp.Results[1])
	}

	// Verify Secret was NOT created in Kubernetes dev cluster!
	secGVR := schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
	if _, err := dynamicClients["dev"].Resource(secGVR).Namespace("payments").Get(baseCtx, "forbidden-secret", metav1.GetOptions{}); err == nil {
		t.Fatal("unauthorized Secret was written to Kubernetes")
	}

	// Verify activity log recorded Application creation and ZERO entries for forbidden-secret.
	var secretAuditCount int
	if err := pool.QueryRow(baseCtx, `SELECT COUNT(*) FROM activity_log_entries WHERE resource_name = 'forbidden-secret'`).Scan(&secretAuditCount); err != nil {
		t.Fatal(err)
	}
	if secretAuditCount != 0 {
		t.Errorf("expected 0 audit log entries for denied Secret, got %d", secretAuditCount)
	}

	// 2. REST /apply in payments/prod and billing/dev MUST return 403 Forbidden and write nothing!
	prodPayload := `{
		"resources": [{
			"apiVersion": "nais.io/v1alpha1",
			"kind": "Application",
			"metadata": {"name": "checkout", "namespace": "payments"},
			"spec": {"image": "ghcr.io/nais/checkout:v1"}
		}]
	}`
	prodRec, _ := postApply(devWriterActor, "/api/v1/teams/payments/environments/prod/apply", prodPayload)
	if prodRec.Code != http.StatusForbidden {
		t.Errorf("expected 403 for prod apply, got %d: %s", prodRec.Code, prodRec.Body.String())
	}
	billingRec, _ := postApply(devWriterActor, "/api/v1/teams/billing/environments/dev/apply", prodPayload)
	if billingRec.Code != http.StatusForbidden {
		t.Errorf("expected 403 for billing team apply, got %d: %s", billingRec.Code, billingRec.Body.String())
	}
	adminRec, _ := postApply(tadminActor, "/api/v1/teams/payments/environments/dev/apply", prodPayload)
	if adminRec.Code != http.StatusOK {
		t.Errorf("tenant administrator's matching resource permission should authorize apply, got %d: %s", adminRec.Code, adminRec.Body.String())
	}

	allTeamsID := seedTeamAndUser(t, baseCtx, pool, "", "allteams@example.com")
	allTeamsActor := &user.User{UUID: allTeamsID, Email: "allteams@example.com"}
	if _, err := iam.GrantBinding(setupCtx, tadmin, iam.GrantBindingInput{
		Principal: iam.UserPrincipal(allTeamsID, allTeamsActor.Email),
		RoleID:    iam.RoleIDTeamMember,
		ScopeType: iam.ScopeTenant,
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/api/v1/teams/payments/environments/dev/apply",
		"/api/v1/teams/billing/environments/prod/apply",
	} {
		rec, _ := postApply(allTeamsActor, path, prodPayload)
		if rec.Code != http.StatusOK {
			t.Errorf("all-teams Editor should be able to apply to %s, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}

	// Sync newly applied dev Application into appWatcher cache and test GraphQL domain update!
	appGVR := schema.GroupVersionResource{Group: "nais.io", Version: "v1alpha1", Resource: "applications"}
	createdAppObj, err := dynamicClients["dev"].Resource(appGVR).Namespace("payments").Get(baseCtx, "checkout", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get created checkout app: %v", err)
	}
	_ = createdAppObj

	// Wait briefly for fake informer cache to observe checkout in dev.
	for range 50 {
		if _, err := appWatcher.Get("dev", "payments", "checkout"); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	devCtx := makeCtx(devWriterActor)
	if ok, err := iam.IsDirectTeamMember(devCtx, devWriter, payments); err != nil || !ok {
		t.Errorf("expected devWriter to be direct member of payments: ok=%v err=%v", ok, err)
	}
	if ok, err := iam.IsDirectTeamMember(devCtx, devWriter, billing); err != nil || ok {
		t.Errorf("expected devWriter NOT to be direct member of billing: ok=%v err=%v", ok, err)
	}

	newImg := "ghcr.io/nais/checkout:v2"
	// Authorize & update Application in payments/dev via domain path!
	updCheck, err := iam.UpdateResourceCheck(application.PermissionUpdate, payments, "dev", application.TargetKindApplication, "checkout", nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	updCtx, err := iam.Check(devCtx, updCheck)
	if err != nil {
		t.Fatalf("expected GraphQL updateApplication check allowed in dev: %v", err)
	}
	if _, err := application.Update(updCtx, application.UpdateApplicationInput{
		Name:            "checkout",
		EnvironmentName: "dev",
		TeamSlug:        payments,
		Image:           &newImg,
	}); err != nil {
		t.Fatalf("application.Update in dev failed: %v", err)
	}

	// Secret mutations in payments/dev must be denied for devWriter!
	secCreateCheck, _ := iam.CreateResourceCheck(secret.PermissionCreate, payments, "dev", secret.TargetKindSecret, "s1", nil)
	if _, err := iam.Check(devCtx, secCreateCheck); err == nil {
		t.Error("expected devWriter to be denied secret.PermissionCreate")
	}

	// 3. Two-state label enforcement on Secret updates via secret.UpdateLabels!
	// Seed one matching secret (priority=high) and one non-matching secret (priority=low) managed by console.
	tadminCtx := makeCtx(tadminActor)
	if _, err := secret.Create(tadminCtx, payments, "dev", "sec-low"); err != nil {
		t.Fatalf("seed sec-low: %v", err)
	}
	if _, err := secret.Create(tadminCtx, payments, "dev", "sec-high"); err != nil {
		t.Fatalf("seed sec-high: %v", err)
	}
	// Set initial priority=high on sec-high as tadmin.
	if _, err := secret.UpdateLabels(tadminCtx, payments, "dev", "sec-high", []*model.ResourceLabel{{Key: "priority", Value: "high"}}); err != nil {
		t.Fatalf("seed priority=high on sec-high: %v", err)
	}

	lblCtx := makeCtx(labelWriterActor)
	// Reject turning non-matching sec-low into priority=high!
	if _, err := secret.UpdateLabels(lblCtx, payments, "dev", "sec-low", []*model.ResourceLabel{{Key: "priority", Value: "high"}}); err == nil {
		t.Error("expected labelWriter to be denied adding priority=high to non-matching secret")
	}
	// Reject moving matching sec-high out of scope (priority=low)!
	if _, err := secret.UpdateLabels(lblCtx, payments, "dev", "sec-high", []*model.ResourceLabel{{Key: "priority", Value: "low"}}); err == nil {
		t.Error("expected labelWriter to be denied relabeling matching secret out of scope")
	}
	// Allow updating matching sec-high while keeping priority=high!
	if _, err := secret.UpdateLabels(lblCtx, payments, "dev", "sec-high", []*model.ResourceLabel{
		{Key: "priority", Value: "high"},
		{Key: "team-tag", Value: "payments"},
	}); err != nil {
		t.Errorf("expected labelWriter update keeping priority=high to succeed: %v", err)
	}

	t.Run("secret value patch cannot write to a newer version", func(t *testing.T) {
		client := dynamicClients["dev"].(*dynamicfake.FakeDynamicClient)
		gvr := schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
		secrets := client.Resource(gvr).Namespace(payments.String())
		obj, err := secrets.Get(baseCtx, "sec-high", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		obj.SetResourceVersion("1")
		if _, err := secrets.Update(baseCtx, obj, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		client.PrependReactor("patch", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
			patch := action.(k8stesting.PatchAction)
			if patch.GetName() != "sec-high" {
				return false, nil, nil
			}
			latest, err := client.Tracker().Get(gvr, patch.GetNamespace(), patch.GetName())
			if err != nil {
				return true, nil, err
			}
			updated := latest.(*unstructured.Unstructured)
			labels := updated.GetLabels()
			labels["priority"] = "low"
			updated.SetLabels(labels)
			updated.SetResourceVersion("2")
			if err := client.Tracker().Update(gvr, updated, patch.GetNamespace()); err != nil {
				return true, nil, err
			}
			return false, nil, nil
		})
		if _, err := secret.AddSecretValue(lblCtx, payments, "dev", "sec-high", &secret.SecretValueInput{Name: "new", Value: "test"}); err == nil || !strings.Contains(err.Error(), "test failed") {
			t.Errorf("expected the version precondition to reject the patch, got %v", err)
		}
		live, err := secrets.Get(baseCtx, "sec-high", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if _, found, err := unstructured.NestedString(live.Object, "data", "new"); err != nil || found {
			t.Errorf("secret changed after a failed version check: found=%v err=%v", found, err)
		}
	})

	// 4. Advance clock to exact instant T (deadline): devWriter loses access and direct membership!
	currentNow = deadline
	expiredRec, _ := postApply(devWriterActor, "/api/v1/teams/payments/environments/dev/apply", prodPayload)
	if expiredRec.Code != http.StatusForbidden {
		t.Errorf("expected 403 at deadline T, got %d: %s", expiredRec.Code, expiredRec.Body.String())
	}
	expiredCtx := makeCtx(devWriterActor)
	var authErr *iam.AuthorizationError
	if _, err := iam.Check(expiredCtx, updCheck); !errors.As(err, &authErr) {
		t.Errorf("expected AuthorizationError at deadline T, got %v", err)
	}
	if ok, err := iam.IsDirectTeamMember(expiredCtx, devWriter, payments); err != nil || ok {
		t.Errorf("expected direct membership to end at deadline T: ok=%v err=%v", ok, err)
	}
}
