package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/99designs/gqlgen/graphql/handler"
	"github.com/99designs/gqlgen/graphql/playground"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/activitylog/webhook"
	"github.com/nais/api/internal/alerts"
	"github.com/nais/api/internal/auth/authn"
	"github.com/nais/api/internal/auth/authz"
	"github.com/nais/api/internal/auth/iam"
	"github.com/nais/api/internal/auth/middleware"
	"github.com/nais/api/internal/cost"
	"github.com/nais/api/internal/database"
	"github.com/nais/api/internal/database/notify"
	"github.com/nais/api/internal/deployment"
	"github.com/nais/api/internal/environment"
	"github.com/nais/api/internal/feature"
	"github.com/nais/api/internal/github/repository"
	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/graph/loader"
	"github.com/nais/api/internal/grpc/grpcworkload"
	"github.com/nais/api/internal/issue"
	apik8s "github.com/nais/api/internal/kubernetes"
	"github.com/nais/api/internal/kubernetes/crd"
	"github.com/nais/api/internal/kubernetes/event"
	"github.com/nais/api/internal/kubernetes/watcher"
	"github.com/nais/api/internal/kubernetes/watchers"
	"github.com/nais/api/internal/loki"
	"github.com/nais/api/internal/metrics"
	"github.com/nais/api/internal/persistence/aivencredentials"
	"github.com/nais/api/internal/persistence/bigquery"
	"github.com/nais/api/internal/persistence/bucket"
	"github.com/nais/api/internal/persistence/kafkatopic"
	"github.com/nais/api/internal/persistence/opensearch"
	"github.com/nais/api/internal/persistence/postgres"
	"github.com/nais/api/internal/persistence/sqlinstance"
	"github.com/nais/api/internal/persistence/valkey"
	"github.com/nais/api/internal/price"
	fakeprice "github.com/nais/api/internal/price/fake"
	"github.com/nais/api/internal/reconciler"
	"github.com/nais/api/internal/search"
	"github.com/nais/api/internal/serviceaccount"
	"github.com/nais/api/internal/servicemaintenance"
	"github.com/nais/api/internal/session"
	"github.com/nais/api/internal/team"
	"github.com/nais/api/internal/thirdparty/aiven"
	"github.com/nais/api/internal/thirdparty/hookd"
	"github.com/nais/api/internal/thirdparty/promclient"
	promfake "github.com/nais/api/internal/thirdparty/promclient/fake"
	"github.com/nais/api/internal/tunnel"
	"github.com/nais/api/internal/unleash"
	"github.com/nais/api/internal/user"
	"github.com/nais/api/internal/usersync"
	"github.com/nais/api/internal/utilization"
	"github.com/nais/api/internal/v0s"
	"github.com/nais/api/internal/workload"
	"github.com/nais/api/internal/workload/application"
	"github.com/nais/api/internal/workload/config"
	"github.com/nais/api/internal/workload/instancegroup"
	"github.com/nais/api/internal/workload/job"
	"github.com/nais/api/internal/workload/logging"
	"github.com/nais/api/internal/workload/podlog"
	fakepodlog "github.com/nais/api/internal/workload/podlog/fake"
	"github.com/nais/api/internal/workload/secret"
	"github.com/nais/api/pkg/apiclient/protoapi"
	"github.com/rs/cors"
	"github.com/sirupsen/logrus"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/sync/errgroup"
)

func runHTTPServer(
	ctx context.Context,
	fakes Fakes,
	listenAddress string,

	jwtMiddleware func(http.Handler) http.Handler,
	k8sSAMiddleware func(http.Handler) http.Handler,
	githubOIDCMiddleware func(http.Handler) http.Handler,
	authHandler authn.Handler,
	graphHandler *handler.Server,
	lokiProxy http.Handler,
	contextDependencies func(http.Handler) http.Handler,
	log logrus.FieldLogger,
) error {
	router := newHTTPRouter(fakes, jwtMiddleware, k8sSAMiddleware, githubOIDCMiddleware, authHandler, graphHandler, lokiProxy, contextDependencies)
	return serveHTTP(ctx, listenAddress, router, log)
}

func newHTTPRouter(
	fakes Fakes,
	jwtMiddleware func(http.Handler) http.Handler,
	k8sSAMiddleware func(http.Handler) http.Handler,
	githubOIDCMiddleware func(http.Handler) http.Handler,
	authHandler authn.Handler,
	graphHandler *handler.Server,
	lokiProxy http.Handler,
	contextDependencies func(http.Handler) http.Handler,
) http.Handler {
	router := chi.NewRouter()
	router.Method(
		"GET", "/",
		otelhttp.NewHandler(playground.Handler("GraphQL playground", "/graphql"), "playground"),
	)

	router.Group(func(r chi.Router) {
		middlewares := []func(http.Handler) http.Handler{
			contextDependencies,
			cors.New(
				cors.Options{
					AllowedOrigins:   []string{"https://*", "http://*"},
					AllowedMethods:   []string{"GET", "POST", "OPTIONS"},
					AllowCredentials: true,
				},
			).Handler,
		}

		if fakes.WithInsecureUserHeader {
			middlewares = append(middlewares, middleware.InsecureUserHeader())
		}

		if jwtMiddleware != nil {
			middlewares = append(middlewares, jwtMiddleware)
		}

		middlewares = append(
			middlewares,
			middleware.ApiKeyAuthentication(),
			middleware.Oauth2Authentication(authHandler),
		)

		if k8sSAMiddleware != nil {
			middlewares = append(middlewares, k8sSAMiddleware)
		}

		if githubOIDCMiddleware != nil {
			middlewares = append(middlewares, githubOIDCMiddleware)
		}

		middlewares = append(
			middlewares,
			middleware.RequireAuthenticatedUser(),
		)
		r.Use(middlewares...)
		r.Route("/graphql", func(r chi.Router) {
			r.Use(otelhttp.NewMiddleware(
				"graphql",
				otelhttp.WithPublicEndpointFn(func(*http.Request) bool { return true }),
				otelhttp.WithSpanOptions(trace.WithAttributes(semconv.ServiceName("http"))),
			))
			r.Method("POST", "/", graphHandler)
		})
		r.Mount("/api/loki", otelhttp.NewHandler(http.StripPrefix("/api", postgres.WithLogScope(lokiProxy)), "loki"))
	})

	router.Route("/oauth2", func(r chi.Router) {
		r.Use(contextDependencies)
		r.Get("/login", authHandler.Login)
		r.Get("/logout", authHandler.Logout)
		r.Get("/callback", authHandler.Callback)
	})

	return router
}

func serveHTTP(ctx context.Context, listenAddress string, router http.Handler, log logrus.FieldLogger) error {
	srv := &http.Server{
		Addr:              listenAddress,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
	}

	wg, ctx := errgroup.WithContext(ctx)
	wg.Go(func() error {
		<-ctx.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		log.Infof("HTTP server shutting down...")
		if err := srv.Shutdown(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.WithError(err).Infof("HTTP server shutdown failed")
			return err
		}
		return nil
	})

	wg.Go(func() error {
		log.Infof("HTTP server accepting requests on %q", listenAddress)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.WithError(err).Infof("unexpected error from HTTP server")
			return err
		}
		log.Infof("HTTP server finished, terminating...")
		return nil
	})
	return wg.Wait()
}

func ConfigureGraph(
	ctx context.Context,
	fakes Fakes,
	watchers *watchers.Watchers,
	watcherMgr *watcher.Manager,
	mgmtWatcherMgr *watcher.Manager,
	pool *pgxpool.Pool,
	k8sClients apik8s.ClusterConfigMap,
	serviceMaintenanceManager *servicemaintenance.Manager,
	aivenClient aiven.AivenClient,
	aivenProjects aiven.Projects,
	kafkaEnvironments kafkatopic.Environments,
	v0sMgr *v0s.Manager,
	tenantName string,
	clusters []string,
	hookdClient hookd.Client,
	unleashCfg UnleashConfig,
	allowedClusters []string,
	environmentDestinations logging.EnvironmentDestinations,
	notifier *notify.Notifier,
	lokiClient loki.Client,
	auditLogProjectID string,
	auditLogLocation string,
	googleServiceAccountEmail string,
	webhookDispatcher *webhook.Dispatcher,
	log logrus.FieldLogger,
) (func(http.Handler) http.Handler, error) {
	if err := kafkaEnvironments.Validate(clusters); err != nil {
		return nil, fmt.Errorf("configure Kafka environments: %w", err)
	}
	logStep := func(name string, fn func() error) error {
		log.WithField("step", name).Info("starting setup step")
		start := time.Now()
		if err := fn(); err != nil {
			log.WithField("step", name).WithField("duration", time.Since(start).String()).WithError(err).Error("setup step failed")
			return err
		}
		log.WithField("step", name).WithField("duration", time.Since(start).String()).Info("setup step completed")
		return nil
	}

	var searcher search.Client
	if err := logStep("search.New", func() error {
		var err error
		searcher, err = search.New(ctx, pool, log.WithField("subsystem", "search_bleve"))
		if err != nil {
			return fmt.Errorf("init bleve: %w", err)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	// Searchers searchers
	if err := logStep("register searchers", func() error {
		application.AddSearch(searcher, watchers.AppWatcher)
		job.AddSearch(searcher, watchers.JobWatcher)
		bigquery.AddSearch(searcher, watchers.BqWatcher)
		bucket.AddSearch(searcher, watchers.BucketWatcher)
		kafkatopic.AddSearch(searcher, watchers.KafkaTopicWatcher)
		opensearch.AddSearch(searcher, watchers.OpenSearchWatcher)
		sqlinstance.AddSearchSQLInstance(searcher, watchers.SqlInstanceWatcher)
		postgres.AddSearchPostgres(searcher, watchers.PostgresWatcher)
		valkey.AddSearch(searcher, watchers.ValkeyWatcher)
		team.AddSearch(searcher, pool, notifier, log.WithField("subsystem", "team_search"))
		return nil
	}); err != nil {
		return nil, err
	}

	// Re-index all to initialize the search index
	if err := logStep("searcher.ReIndex", func() error {
		if err := searcher.ReIndex(ctx); err != nil {
			return fmt.Errorf("reindex all: %w", err)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	var sqlAdminService *sqlinstance.Client
	if err := logStep("sqlinstance.NewClient", func() error {
		var err error
		sqlAdminService, err = sqlinstance.NewClient(ctx, log, sqlinstance.WithFakeClients(fakes.WithFakeCloudSQL), sqlinstance.WithInstanceWatcher(watchers.SqlInstanceWatcher))
		if err != nil {
			return fmt.Errorf("create SQL Admin service: %w", err)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	var priceRetriever price.Retriever
	if err := logStep("price.NewClient", func() error {
		if fakes.WithFakePriceClient {
			priceRetriever = fakeprice.NewClient()
			log.Warn("Using fake price retriever")
			return nil
		}
		var err error
		priceRetriever, err = price.NewClient(ctx, log)
		if err != nil {
			return fmt.Errorf("create price service: %w", err)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	var prometheusClient promclient.Client
	if err := logStep("promclient.New", func() error {
		if fakes.WithFakePrometheus {
			prometheusClient = promfake.NewFakeClient(nil, nil)
			return nil
		}
		var err error
		prometheusClient, err = promclient.New(tenantName, log)
		if err != nil {
			return fmt.Errorf("create utilization client: %w", err)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	var podLogStreamer podlog.Streamer
	var secretClientCreator secret.ClientCreator
	if err := logStep("podlog/secret client setup", func() error {
		if fakes.WithFakeKubernetes {
			podLogStreamer = fakepodlog.NewLogStreamer()
			secretClientCreator = secret.CreatorFromClients(watcherMgr.GetDynamicClients())
			return nil
		}
		clients, err := apik8s.NewClientSets(k8sClients)
		if err != nil {
			return fmt.Errorf("create k8s client sets: %w", err)
		}
		podLogStreamer = podlog.NewLogStreamer(clients, log)
		secretClientCreator = secret.CreatorFromConfig(ctx, k8sClients)
		return nil
	}); err != nil {
		return nil, err
	}

	dynamicClients := watcherMgr.GetDynamicClients()

	var backupArchiveStore postgres.BackupArchiveStore
	if err := logStep("postgres.BackupArchiveStore", func() error {
		if fakes.WithFakeKubernetes {
			backupArchiveStore = postgres.NewFakeBackupArchiveStore()
			return nil
		}
		if googleServiceAccountEmail == "" {
			log.Warn("GOOGLE_SERVICE_ACCOUNT_EMAIL not set; Postgres backup download URLs disabled")
			return nil
		}
		var err error
		backupArchiveStore, err = postgres.NewGCSBackupArchiveStore(ctx, googleServiceAccountEmail)
		if err != nil {
			return fmt.Errorf("create Postgres backup archive store: %w", err)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	var costOpts []cost.Option
	if fakes.WithFakeCostClient {
		costOpts = append(costOpts, cost.WithClient(cost.NewFakeClient()))
	}

	syncCtx, cancelSync := context.WithTimeout(ctx, 2*time.Minute)
	defer cancelSync()
	_ = logStep("watcherMgr.WaitForReady", func() error {
		if !watcherMgr.WaitForReady(syncCtx) {
			log.Warn("timed out waiting for watchers to be ready; continuing startup, /readyz will report not-ready until caches sync")
		}
		return nil
	})
	_ = logStep("mgmtWatcherMgr.WaitForReady", func() error {
		if !mgmtWatcherMgr.WaitForReady(syncCtx) {
			log.Warn("timed out waiting for management watchers to be ready; continuing startup, /readyz will report not-ready until caches sync")
		}
		return nil
	})

	setupContext := func(ctx context.Context) context.Context {
		ctx = crd.NewLoaderContext(ctx, watchers.AvailableValues)
		ctx = podlog.NewLoaderContext(ctx, podLogStreamer)
		ctx = application.NewLoaderContext(ctx, watchers.AppWatcher, watchers.IngressWatcher, watchers.HorizontalPodAutoscalerWatcher, log)
		ctx = bigquery.NewLoaderContext(ctx, watchers.BqWatcher)
		ctx = bucket.NewLoaderContext(ctx, watchers.BucketWatcher)
		ctx = job.NewLoaderContext(ctx, watchers.JobWatcher, watchers.RunWatcher)
		ctx = kafkatopic.NewLoaderContext(ctx, watchers.KafkaTopicWatcher, log, kafkaEnvironments)
		ctx = workload.NewLoaderContext(ctx, watchers.PodWatcher)
		ctx = secret.NewLoaderContext(ctx, watchers.SecretWatcher, secretClientCreator, dynamicClients, clusters, log)
		ctx = config.NewLoaderContext(ctx, watchers.ConfigWatcher, log)
		ctx = instancegroup.NewLoaderContext(ctx, watchers.ReplicaSetWatcher, watchers.PodWatcher, watchers.AppWatcher, dynamicClients, log)
		ctx = aiven.NewLoaderContext(ctx, aivenProjects)
		ctx = opensearch.NewLoaderContext(ctx, tenantName, watchers.OpenSearchWatcher, watchers.NaisOpenSearchWatcher, aivenClient, log)
		ctx = valkey.NewLoaderContext(ctx, tenantName, watchers.ValkeyWatcher, watchers.NaisValkeyWatcher, aivenClient, log)
		ctx = price.NewLoaderContext(ctx, priceRetriever, log)
		ctx = utilization.NewLoaderContext(ctx, prometheusClient, log)
		ctx = alerts.NewLoaderContext(ctx, prometheusClient, log)
		ctx = metrics.NewLoaderContext(ctx, prometheusClient, log)
		ctx = sqlinstance.NewLoaderContext(ctx, sqlAdminService, watchers.SqlDatabaseWatcher, watchers.SqlInstanceWatcher, auditLogProjectID, auditLogLocation)
		ctx = postgres.NewLoaderContext(ctx, watchers.PostgresWatcher, watchers.PostgresBackupWatcher, auditLogProjectID, auditLogLocation, tenantName, dynamicClients, postgres.WithBackupArchiveStore(backupArchiveStore))
		ctx = aivencredentials.NewClientContext(ctx, dynamicClients, log)
		ctx = database.NewLoaderContext(ctx, pool)
		ctx = issue.NewContext(ctx, pool)
		ctx = team.NewLoaderContext(ctx, pool, watchers.NamespaceWatcher)
		ctx = loki.NewLoaderContext(ctx, lokiClient)
		ctx = user.NewLoaderContext(ctx, pool)
		ctx = usersync.NewLoaderContext(ctx, pool)
		ctx = cost.NewLoaderContext(ctx, pool, costOpts...)
		ctx = repository.NewLoaderContext(ctx, pool)
		ctx = authz.NewLoaderContext(ctx, pool)
		ctx = iam.NewContext(
			ctx,
			pool,
			iam.WithEnforcementMode(iam.ModeFromEnv()),
			iam.WithTeamGroupResolver(team.ListGoogleGroupByTeamSlugs),
		)
		ctx = activitylog.NewLoaderContext(ctx, pool)
		ctx = event.NewLoaderContext(ctx, pool)
		ctx = v0s.WithManager(ctx, v0sMgr)
		ctx = v0s.NewLoaderContext(ctx, func(ctx context.Context) (*protoapi.ListWorkloadImagesResponse, error) {
			for _, env := range watchers.AppWatcher.EnvironmentNames() {
				if !watchers.AppWatcher.HasSynced(env) || !watchers.JobWatcher.HasSynced(env) {
					return nil, apierror.Errorf("Workload inventory is not ready; vulnerability coverage is unavailable.")
				}
			}
			return grpcworkload.NewServer(watchers.AppWatcher, watchers.JobWatcher).ListImages(ctx, &protoapi.ListWorkloadImagesRequest{})
		})
		ctx = servicemaintenance.NewLoaderContext(ctx, serviceMaintenanceManager, log)
		ctx = reconciler.NewLoaderContext(ctx, pool)
		ctx = deployment.NewLoaderContext(ctx, pool, hookdClient)
		ctx = serviceaccount.NewLoaderContext(ctx, pool)
		ctx = session.NewLoaderContext(ctx, pool)
		ctx = search.NewLoaderContext(ctx, pool, searcher)
		ctx = unleash.NewLoaderContext(ctx, tenantName, watchers.UnleashWatcher, unleashCfg.Enabled, unleashCfg.BifrostAPIURL, unleashCfg.BifrostAPIKey, allowedClusters, log)
		ctx = tunnel.WithLoaders(ctx, tunnel.NewLoaders(watchers.TunnelWatcher))
		ctx = logging.NewPackageContext(ctx, tenantName, environmentDestinations)
		ctx = environment.NewLoaderContext(ctx, pool)
		ctx = webhook.NewLoaderContext(ctx, pool, webhookDispatcher)
		unleashAvailable := unleashCfg.Enabled && watchers.UnleashWatcher != nil && watchers.UnleashWatcher.Enabled()
		ctx = feature.NewLoaderContext(
			ctx,
			unleashAvailable,
			watchers.ValkeyWatcher.Enabled(),
			watchers.KafkaTopicWatcher.Enabled(),
			watchers.OpenSearchWatcher.Enabled(),
		)
		return ctx
	}

	return loader.Middleware(setupContext), nil
}
