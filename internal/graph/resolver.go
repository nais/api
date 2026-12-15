package graph

import (
	"fmt"
	"time"

	"github.com/99designs/gqlgen/graphql"
	"github.com/99designs/gqlgen/graphql/handler"
	"github.com/99designs/gqlgen/graphql/handler/extension"
	"github.com/99designs/gqlgen/graphql/handler/lru"
	"github.com/99designs/gqlgen/graphql/handler/transport"
	"github.com/nais/api/internal/graph/apierror"
	"github.com/nais/api/internal/graph/gengql"
	"github.com/nais/api/internal/usersync/usersyncer"
	"github.com/ravilushqa/otelgqlgen"
	"github.com/sirupsen/logrus"
	"github.com/vektah/gqlparser/v2/ast"
	"go.opentelemetry.io/otel"
)

type Resolver struct {
	tenantName  string
	pubsubTopic PubsubTopic
	log         logrus.FieldLogger
	userSync    *usersyncer.Usersynchronizer
}

type ResolverOption func(*Resolver)

func WithUserSync(syncer *usersyncer.Usersynchronizer) ResolverOption {
	return func(r *Resolver) {
		r.userSync = syncer
	}
}

func WithLogger(log logrus.FieldLogger) ResolverOption {
	return func(r *Resolver) {
		r.log = log
	}
}

func NewResolver(tenantName string, topic PubsubTopic, opts ...ResolverOption) *Resolver {
	resolver := &Resolver{
		tenantName:  tenantName,
		pubsubTopic: topic,
	}

	for _, opt := range opts {
		opt(resolver)
	}

	if resolver.log == nil {
		resolver.log = logrus.StandardLogger()
	}

	return resolver
}

type HandlerOption func(*deprecationTracer)

func WithDeprecatedFieldObserver(observer DeprecatedFieldObserver) HandlerOption {
	return func(t *deprecationTracer) { t.observer = observer }
}

func NewHandler(config gengql.Config, log logrus.FieldLogger, opts ...HandlerOption) (*handler.Server, error) {
	metricsMiddleware, err := NewMetrics(otel.Meter("graph"))
	if err != nil {
		return nil, fmt.Errorf("create metrics middleware: %w", err)
	}

	deprecationTracer, err := newDeprecationTracer(otel.Meter("graph"))
	if err != nil {
		return nil, fmt.Errorf("create deprecation tracer: %w", err)
	}

	for _, opt := range opts {
		opt(deprecationTracer)
	}

	schema := gengql.NewExecutableSchema(config)
	graphHandler := handler.New(schema)
	graphHandler.Use(metricsMiddleware)
	graphHandler.AddTransport(SSE{KeepAlivePingInterval: 10 * time.Second})
	graphHandler.AddTransport(transport.Options{})
	graphHandler.AddTransport(transport.POST{})
	graphHandler.SetQueryCache(lru.New[*ast.QueryDocument](1000))
	graphHandler.Use(extension.Introspection{})
	graphHandler.Use(extension.AutomaticPersistedQuery{
		Cache: lru.New[string](100),
	})
	graphHandler.SetErrorPresenter(apierror.GetErrorPresenter(log))
	graphHandler.Use(otelgqlgen.Middleware(
		otelgqlgen.WithoutVariables(),
		otelgqlgen.WithCreateSpanFromFields(func(ctx *graphql.FieldContext) bool {
			return ctx.IsResolver
		}),
	))
	graphHandler.Use(extension.FixedComplexityLimit(100_000_000))
	graphHandler.Use(deprecationTracer)

	return graphHandler, nil
}
