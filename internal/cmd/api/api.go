package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"cloud.google.com/go/pubsub"
	aiven_service "github.com/aiven/go-client-codegen"
	"github.com/joho/godotenv"
	"github.com/nais/api/internal/activitylog"
	"github.com/nais/api/internal/activitylog/webhook"
	"github.com/nais/api/internal/apply"
	"github.com/nais/api/internal/auth/authn"
	"github.com/nais/api/internal/auth/middleware"
	"github.com/nais/api/internal/database"
	"github.com/nais/api/internal/database/notify"
	"github.com/nais/api/internal/deployment"
	"github.com/nais/api/internal/environmentmapper"
	"github.com/nais/api/internal/graph"
	"github.com/nais/api/internal/graph/gengql"
	"github.com/nais/api/internal/grpc"
	"github.com/nais/api/internal/issue/checker"
	"github.com/nais/api/internal/kubernetes"
	"github.com/nais/api/internal/kubernetes/event"
	"github.com/nais/api/internal/kubernetes/fake"
	"github.com/nais/api/internal/kubernetes/watcher"
	"github.com/nais/api/internal/kubernetes/watchers"
	"github.com/nais/api/internal/leaderelection"
	"github.com/nais/api/internal/logger"
	"github.com/nais/api/internal/loki"
	"github.com/nais/api/internal/persistence/sqlinstance"
	restserver "github.com/nais/api/internal/rest"
	"github.com/nais/api/internal/serviceaccount"
	"github.com/nais/api/internal/servicemaintenance"
	"github.com/nais/api/internal/slug"
	"github.com/nais/api/internal/thirdparty/aiven"
	"github.com/nais/api/internal/thirdparty/hookd"
	fakehookd "github.com/nais/api/internal/thirdparty/hookd/fake"
	"github.com/nais/api/internal/unleash"
	"github.com/sethvargo/go-envconfig"
	"github.com/sirupsen/logrus"
	"golang.org/x/sync/errgroup"
	"k8s.io/client-go/dynamic"
	k8s "k8s.io/client-go/kubernetes"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
)

const (
	exitCodeSuccess = iota
	exitCodeLoggerError
	exitCodeRunError
	exitCodeConfigError
	exitCodeEnvFileError
)

func Run(ctx context.Context) {
	log := logrus.StandardLogger()

	if err := loadEnvFile(log); err != nil {
		log.WithError(err).Errorf("error loading .env file")
		os.Exit(exitCodeEnvFileError)
	}

	if _, ok := os.LookupEnv("WITH_FAKE_CLIENTS"); ok {
		log.Errorf("WITH_FAKE_CLIENTS should no longer be used. Update your .env file or environment variables.")
		log.Errorf("See .env.example for new environment variables.")
		os.Exit(1)
	}

	cfg, err := NewConfig(ctx, envconfig.OsLookuper())
	if err != nil {
		log.WithError(err).Errorf("error when processing configuration")
		os.Exit(exitCodeConfigError)
	}

	appLogger, err := logger.New(cfg.LogFormat, cfg.LogLevel)
	if err != nil {
		log.WithError(err).Errorf("error when creating application logger")
		os.Exit(exitCodeLoggerError)
	}

	cfg.Fakes.Inform(appLogger)

	err = run(ctx, cfg, appLogger)
	if err != nil {
		appLogger.WithError(err).Errorf("error in run()")
		os.Exit(exitCodeRunError)
	}

	os.Exit(exitCodeSuccess)
}

func run(ctx context.Context, cfg *Config, log logrus.FieldLogger) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	ctx, signalStop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer signalStop()

	_, promReg, err := newMeterProvider(ctx)
	if err != nil {
		return fmt.Errorf("create metric meter: %w", err)
	}

	log.Info("connecting to database")
	dbSettings := []database.OptFunc{}
	if cfg.WithSlowQueryLogger {
		dbSettings = append(dbSettings, database.WithSlowQueryLogger(10*time.Millisecond))
	}
	if cfg.CloudSQLInstance != "" {
		dbSettings = append(dbSettings, database.WithCloudSQLInstance(cfg.CloudSQLInstance))
	}

	pool, err := database.New(ctx, cfg.DatabaseConnectionString, log.WithField("subsystem", "database"), dbSettings...)
	if err != nil {
		return fmt.Errorf("setting up database: %w", err)
	}
	defer pool.Close()

	environmentmapper.SetMapping(cfg.ReplaceEnvironmentNames)

	if err := syncEnvironments(ctx, pool, cfg.K8s.ClusterList(), cfg.K8s.OIDCIssuers); err != nil {
		return err
	}

	scheme, err := kubernetes.NewScheme()
	if err != nil {
		return fmt.Errorf("create k8s scheme: %w", err)
	}

	watcherOpts := []watcher.Option{}
	if cfg.Fakes.WithFakeKubernetes {
		watcherOpts = append(watcherOpts, watcher.WithClientCreator(fake.Clients(os.DirFS("./data/k8s"))))
	}

	mgmtWatcherOpts := []watcher.Option{}
	if cfg.Fakes.WithFakeKubernetes || cfg.Fakes.WithFakeManagementKubernetes {
		mgmtWatcherOpts = append(mgmtWatcherOpts, watcher.WithClientCreator(fake.Clients(os.DirFS("./data/k8s"))))
	}

	clusterConfig, err := kubernetes.CreateClusterConfigMap(cfg.Tenant, cfg.K8s.Clusters, cfg.K8s.StaticClusters)
	if err != nil {
		return fmt.Errorf("creating cluster config map: %w", err)
	}

	watcherMgr, err := watcher.NewManager(scheme, clusterConfig, log.WithField("subsystem", "k8s_watcher"), watcherOpts...)
	if err != nil {
		return fmt.Errorf("create k8s watcher manager: %w", err)
	}
	defer watcherMgr.Stop()

	mgmtWatcherMgr, err := watcher.NewManager(scheme, kubernetes.ClusterConfigMap{"management": nil}, log.WithField("subsystem", "k8s_watcher"), mgmtWatcherOpts...)
	if err != nil {
		return fmt.Errorf("create k8s watcher manager for management: %w", err)
	}
	defer mgmtWatcherMgr.Stop()

	// Cancel the context before the watcher managers try to stop (defers run LIFO).
	// Without this, watcherMgr.Stop() and mgmtWatcherMgr.Stop() may block indefinitely
	// waiting for goroutines that need context cancellation to exit.
	defer cancel()

	watchers := watchers.SetupWatchers(ctx, watcherMgr, mgmtWatcherMgr, cfg.Unleash.Enabled)

	pubsubClient, err := pubsub.NewClient(ctx, cfg.GoogleManagementProjectID)
	if err != nil {
		return err
	}
	pubsubTopic := pubsubClient.Topic(cfg.PubSub.APITopic)

	usersyncLog := log.WithField("subsystem", "usersync")
	userSync, err := newUsersyncer(ctx, pool, cfg, usersyncLog)
	if err != nil {
		return fmt.Errorf("set up usersyncer: %w", err)
	}

	deprecatedUsage := serviceaccount.NewDeprecatedGraphQLTracker(pool, log.WithField("subsystem", "deprecated_graphql_usage"))
	graphHandler, err := graph.NewHandler(gengql.Config{
		Resolvers: graph.NewResolver(
			cfg.Tenant,
			&graph.TopicWrapper{Topic: pubsubTopic},
			graph.WithLogger(log),
			graph.WithUserSync(userSync),
		),
		Complexity: gengql.NewComplexityRoot(),
	}, log.WithField("subsystem", "graph"), graph.WithDeprecatedFieldObserver(deprecatedUsage.Observe))
	if err != nil {
		return fmt.Errorf("create graph handler: %w", err)
	}

	authHandler, err := setupAuthHandler(ctx, cfg.OAuth, log.WithField("subsystem", "auth"))
	if err != nil {
		return err
	}

	var aivenClient aiven.AivenClient
	if cfg.Fakes.WithFakeAivenClient {
		aivenClient = aiven.NewFakeAivenClient()
	} else {
		pureClient, err := aiven_service.NewClient(
			aiven_service.TokenOpt(cfg.Aiven.Token),
			aiven_service.UserAgentOpt("nais-api"),
		)
		if err != nil {
			return err
		}
		aivenClient = aiven.NewClient(pureClient)
	}

	serviceMaintenanceManager, err := servicemaintenance.NewManager(ctx, aivenClient, log.WithField("subsystem", "maintenance"))
	if err != nil {
		return err
	}

	var mgmtK8sClient k8s.Interface
	v0sMgr, err := newV0sManager(cfg, watchers, log)
	if err != nil {
		return err
	}
	defer func() {
		if err := v0sMgr.Close(); err != nil {
			log.WithError(err).Warn("close v0s client")
		}
	}()

	if cfg.Fakes.WithFakeKubernetes || cfg.Fakes.WithFakeManagementKubernetes {
		mgmtK8sClient = k8sfake.NewSimpleClientset()
	} else {
		cfg, err := rest.InClusterConfig()
		if err != nil {
			return fmt.Errorf("creating in-cluster config: %w", err)
		}
		mgmtK8sClient, err = k8s.NewForConfig(cfg)
		if err != nil {
			return fmt.Errorf("creating k8s client: %w", err)
		}
	}

	var hookdClient hookd.Client
	if cfg.Fakes.WithFakeHookd {
		hookdClient = fakehookd.New()
	} else {
		hookdClient = hookd.New(cfg.Hookd.Endpoint, cfg.Hookd.PSK, log.WithField("client", "hookd"))
	}

	if err := leaderelection.Start(ctx, mgmtK8sClient, cfg.LeaseName, cfg.LeaseNamespace, log.WithField("subsystem", "leaderelection")); err != nil {
		return fmt.Errorf("starting leader election: %w", err)
	}

	wg, ctx := errgroup.WithContext(ctx)

	// Notifier to use only one connection to the database for LISTEN/NOTIFY pattern
	notifier := notify.New(pool, log.WithField("subsystem", "notifier"))
	go notifier.Run(ctx)

	// Webhook dispatcher — drains the webhook_events outbox table on PG NOTIFY
	webhookDispatcher, err := webhook.NewDispatcher(pool, notifier, "https://console."+cfg.Tenant+".cloud.nais.io/cloudevents", cfg.Fakes.WithInsecureWebhookURLs, watchers.IngressWatcher, log)
	if err != nil {
		return fmt.Errorf("creating webhook dispatcher: %w", err)
	}
	wg.Go(func() error {
		if !watchers.IngressWatcher.WaitForCacheSync(ctx) {
			return ctx.Err()
		}
		webhookDispatcher.Run(ctx)
		return nil
	})

	if !cfg.Fakes.WithFakeKubernetes {
		k8sClients, err := kubernetes.NewClientSets(clusterConfig)
		if err != nil {
			return fmt.Errorf("creating k8s clients: %w", err)
		}

		log.WithField("envs", len(k8sClients)).Info("Start event watcher")
		eventWatcher, err := event.NewWatcher(pool, pubsubClient.Subscription(cfg.PubSub.EventsSubscription), k8sClients, watchers.PodWatcher, watchers.ReplicaSetWatcher, watchers.RunWatcher, watcherMgr.ResourceMappers(), log.WithField("subsystem", "event_watcher"))
		if err != nil {
			return fmt.Errorf("creating event watcher: %w", err)
		}
		go eventWatcher.Run(ctx)
	} else {
		log.Info("Start fake event watcher")
		eventWatcher, err := event.NewWatcher(pool, pubsubClient.Subscription(cfg.PubSub.EventsSubscription), nil, watchers.PodWatcher, watchers.ReplicaSetWatcher, watchers.RunWatcher, watcherMgr.ResourceMappers(), log.WithField("subsystem", "event_watcher"))
		if err != nil {
			return fmt.Errorf("creating event watcher: %w", err)
		}
		go eventWatcher.Run(ctx)
	}

	var jwtMiddleware func(next http.Handler) http.Handler
	if !cfg.JWT.SkipMiddleware {
		orgIDs := []string{cfg.Zitadel.OrganizationID}
		if cfg.Zitadel.NaisOrganizationID != "" {
			orgIDs = append(orgIDs, cfg.Zitadel.NaisOrganizationID)
		}
		jwtMiddleware, err = middleware.JWTAuthentication(ctx, cfg.JWT.Issuer, cfg.JWT.Audience, orgIDs, log.WithField("subsystem", "jwt"))
		if err != nil {
			return fmt.Errorf("failed to create JWT authentication middleware: %w", err)
		}
	}

	var k8sSAMiddleware func(next http.Handler) http.Handler
	if len(cfg.K8s.OIDCIssuers) > 0 {
		k8sSAMiddleware, err = middleware.KubernetesServiceAccountAuthentication(ctx, cfg.K8s.OIDCIssuers, log.WithField("subsystem", "k8s_sa_auth"))
		if err != nil {
			return fmt.Errorf("failed to create kubernetes service account authentication middleware: %w", err)
		}
	}

	githubOIDCMiddleware, err := middleware.GitHubOIDC(ctx, middleware.GitHubOIDCIssuer, log.WithField("subsystem", "github_oidc"))
	if err != nil {
		return fmt.Errorf("failed to create GitHub OIDC middleware: %w", err)
	}

	var lokiClientOpts []loki.OptionFunc
	if addr, ok := os.LookupEnv("LOGGING_LOKI_ADDRESS"); ok {
		lokiClientOpts = append(lokiClientOpts, loki.WithLocalLoki(addr))
	}

	lokiClient, err := loki.NewClient(cfg.Tenant, log.WithField("subsystem", "loki_client"), lokiClientOpts...)
	if err != nil {
		return fmt.Errorf("create loki client: %w", err)
	}

	lokiProxy, err := loki.NewProxy(cfg.Logging.LokiQuerierAddress, log.WithField("subsystem", "loki_proxy"))
	if err != nil {
		return fmt.Errorf("create loki proxy: %w", err)
	}

	contextDependencies, err := ConfigureGraph(
		ctx,
		cfg.Fakes,
		watchers,
		watcherMgr,
		mgmtWatcherMgr,
		pool,
		clusterConfig,
		serviceMaintenanceManager,
		aivenClient,
		cfg.Aiven.Projects,
		cfg.KafkaEnvironments,
		v0sMgr,
		cfg.Tenant,
		cfg.K8s.AllClusterNames(),
		hookdClient,
		cfg.Unleash,
		cfg.K8s.AllClusterNames(),
		cfg.Logging.Destinations,
		notifier,
		lokiClient,
		cfg.AuditLog.ProjectID,
		cfg.AuditLog.Location,
		cfg.GoogleServiceAccountEmail,
		webhookDispatcher,
		log.WithField("subsystem", "http"),
	)
	if err != nil {
		return fmt.Errorf("configure graph: %w", err)
	}

	// HTTP server
	wg.Go(func() error {
		trackerCtx, stopTracker := context.WithCancel(context.WithoutCancel(ctx))
		trackerDone := make(chan struct{})
		go func() {
			defer close(trackerDone)
			deprecatedUsage.Run(trackerCtx)
		}()
		defer func() {
			stopTracker()
			<-trackerDone
		}()
		return runHTTPServer(
			ctx,
			cfg.Fakes,
			cfg.ListenAddress,

			jwtMiddleware,
			k8sSAMiddleware,
			githubOIDCMiddleware,
			authHandler,
			graphHandler,
			lokiProxy,
			contextDependencies,
			log.WithField("subsystem", "http"),
		)
	})
	wg.Go(func() error {
		return runInternalHTTPServer(
			ctx,
			cfg.InternalListenAddress,
			promReg,
			[]ReadinessChecker{watcherMgr, mgmtWatcherMgr},
			log.WithField("subsystem", "internal_http"),
		)
	})

	var dynamicClientFactory apply.DynamicClientFactory
	if cfg.Fakes.WithFakeKubernetes {
		dynamicClients := watcherMgr.GetDynamicClients()
		dynamicClientFactory = func(environmentName string, _ slug.Slug) (dynamic.Interface, error) {
			client, ok := dynamicClients[environmentName]
			if !ok {
				return nil, fmt.Errorf("unknown environment: %q", environmentName)
			}
			return client, nil
		}
	} else {
		dynamicClientFactory = clusterConfig.TeamClient
	}

	wg.Go(func() error {
		return restserver.Run(ctx, restserver.Config{
			ListenAddress:        cfg.RestListenAddress,
			DynamicClient:        dynamicClientFactory,
			ContextMiddleware:    contextDependencies,
			JWTMiddleware:        jwtMiddleware,
			GitHubOIDCMiddleware: githubOIDCMiddleware,
			AuthHandler:          authHandler,
			Fakes: restserver.Fakes{
				WithInsecureUserHeader: cfg.Fakes.WithInsecureUserHeader,
			},
			Log: log.WithField("subsystem", "rest"),
		})
	})

	wg.Go(func() error {
		if err := grpc.Run(ctx, cfg.GRPCListenAddress, pool, watchers.SqlDatabaseWatcher, watchers.PostgresWatcher, watchers.AppWatcher, watchers.JobWatcher, log.WithField("subsystem", "grpc")); err != nil {
			log.WithError(err).Errorf("error in GRPC server")
			return err
		}
		return nil
	})

	if userSync != nil {
		wg.Go(func() error {
			return runUsersync(ctx, userSync, cfg.Usersync.Interval, usersyncLog)
		})
	}

	wg.Go(func() error {
		return costUpdater(ctx, pool, cfg, log.WithField("subsystem", "cost_updater"))
	})

	wg.Go(func() error {
		deployment.RunCleaner(ctx, pool, log.WithField("subsystem", "deployment_cleaner"))
		return nil
	})

	wg.Go(func() error {
		webhook.RunCleaner(ctx, pool, log.WithField("subsystem", "webhook_cleaner"))
		return nil
	})

	wg.Go(func() error {
		event.RunCleaner(ctx, pool, log.WithField("subsystem", "workload_event_cleaner"))
		return nil
	})

	wg.Go(func() error {
		activitylog.RunRefresher(ctx, pool, log.WithField("subsystem", "activitylog_refresher"))
		return nil
	})

	sqlAdminService, err := sqlinstance.NewClient(ctx, log, sqlinstance.WithFakeClients(cfg.Fakes.WithFakeCloudSQL), sqlinstance.WithInstanceWatcher(watchers.SqlInstanceWatcher))
	if err != nil {
		return fmt.Errorf("create SQL Admin service: %w", err)
	}

	// Create Bifrost client for Unleash issue checker
	var bifrostClient unleash.BifrostClient
	if !cfg.Unleash.Enabled || cfg.Unleash.BifrostAPIURL == unleash.FakeBifrostURL {
		bifrostClient = unleash.NewFakeBifrostClient(watchers.UnleashWatcher)
	} else {
		// Reported once here rather than in the constructor, which runs per
		// request via the dataloader. This is the state that starts failing the
		// moment bifrost enables enforcement.
		if unleash.ActiveBifrostAPIKey(cfg.Unleash.BifrostAPIKey) == "" {
			log.Warn("No bifrost API key configured; requests to bifrost will be unauthenticated and will be rejected once bifrost enforces authentication")
		}
		bifrostClient = unleash.NewBifrostClient(cfg.Unleash.BifrostAPIURL, cfg.Unleash.BifrostAPIKey, log.WithField("subsystem", "bifrost_client"))
	}

	issueChecker, err := checker.New(
		checker.Config{
			AivenClient:    aivenClient,
			CloudSQLClient: sqlAdminService,
			V0sClient:      v0sMgr.Vulnerabilities,
			Tenant:         cfg.Tenant,
			Clusters:       cfg.K8s.AllClusterNames(),
			BifrostClient:  bifrostClient,
		},
		pool,
		watchers,
		log.WithField("subsystem", "issue_checker"),
	)
	if err != nil {
		log.WithError(err).Error("setting up issue checker")
		return err
	}

	wg.Go(func() error {
		err = issueChecker.RunChecks(ctx)
		if err != nil {
			log.WithError(err).Error("running issue checks")
		}
		return nil
	})

	<-ctx.Done()
	signalStop()
	log.Infof("shutting down...")

	ch := make(chan error)
	go func() {
		ch <- wg.Wait()
	}()

	select {
	case <-time.After(30 * time.Second):
		log.Warn("timed out waiting for graceful shutdown")
	case err := <-ch:
		return err
	}

	return nil
}

// loadEnvFile will load a .env file if it exists. This is useful for local development.
func loadEnvFile(log logrus.FieldLogger) error {
	if _, err := os.Stat(".env"); errors.Is(err, os.ErrNotExist) {
		log.Infof("no .env file found")
		return nil
	}

	if err := godotenv.Load(".env"); err != nil {
		return err
	}

	log.Infof("loaded .env file")
	return nil
}

func setupAuthHandler(ctx context.Context, cfg oAuthConfig, log logrus.FieldLogger) (authn.Handler, error) {
	cf, err := authn.NewOIDC(ctx, cfg.Issuer, cfg.ClientID, cfg.ClientSecret, cfg.RedirectURL, cfg.AdditionalScopes)
	if err != nil {
		return nil, err
	}
	return authn.New(cf, log), nil
}
