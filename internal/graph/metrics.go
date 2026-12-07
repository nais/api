package graph

import (
	"context"
	"fmt"
	"time"

	"github.com/99designs/gqlgen/graphql"
	"github.com/99designs/gqlgen/graphql/handler/extension"
	"github.com/nais/api/internal/v0s"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type Metrics struct {
	resolverTime               metric.Int64Histogram
	complexity                 metric.Int64Histogram
	vulnerabilityPhaseDuration metric.Float64Histogram
}

var _ interface {
	graphql.HandlerExtension
	graphql.ResponseInterceptor
	graphql.FieldInterceptor
} = &Metrics{}

func NewMetrics(meter metric.Meter) (*Metrics, error) {
	resTime, err := meter.Int64Histogram("gql_query_time", metric.WithDescription("graphql gql query time"), metric.WithUnit("ms"))
	if err != nil {
		return nil, fmt.Errorf("failed to create gql_query_time histogram: %w", err)
	}
	complexity, err := meter.Int64Histogram("gql_query_complexity", metric.WithDescription("query complexity"), metric.WithExplicitBucketBoundaries(1000, 5000, 10000, 20000, 50000, 100000))
	if err != nil {
		return nil, fmt.Errorf("failed to create gql_query_time histogram: %w", err)
	}
	phaseDuration, err := meter.Float64Histogram("gql_v0s_phase_duration",
		metric.WithDescription("Time spent in phases of global vulnerability finding queries"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create gql_v0s_phase_duration histogram: %w", err)
	}

	return &Metrics{
		resolverTime:               resTime,
		complexity:                 complexity,
		vulnerabilityPhaseDuration: phaseDuration,
	}, nil
}

func (a *Metrics) ExtensionName() string {
	return "gqlgen-metrics"
}

func (a *Metrics) Validate(_ graphql.ExecutableSchema) error {
	return nil
}

func (a *Metrics) InterceptResponse(ctx context.Context, next graphql.ResponseHandler) *graphql.Response {
	return next(ctx)
}

func (a *Metrics) InterceptRootField(ctx context.Context, next graphql.RootResolver) graphql.Marshaler {
	stats := extension.GetComplexityStats(ctx)
	if stats == nil {
		return next(ctx)
	}

	a.complexity.Record(ctx, int64(stats.Complexity), metric.WithAttributes(attribute.String("operation", graphql.GetOperationContext(ctx).Operation.Name)))
	return next(ctx)
}

func (a *Metrics) InterceptField(ctx context.Context, next graphql.Resolver) (any, error) {
	fc := graphql.GetFieldContext(ctx)
	if !fc.IsResolver {
		return next(ctx)
	}
	if fc.Field.ObjectDefinition.Name == "Query" && fc.Field.Name == "vulnerabilityFindings" {
		summaryOnly := false
		for _, field := range graphql.CollectFieldsCtx(ctx, nil) {
			if field.Name == "summary" {
				summaryOnly = true
			} else if field.Name != "__typename" {
				summaryOnly = false
				break
			}
		}
		ctx = v0s.WithQueryPhaseMetrics(ctx, a.vulnerabilityPhaseDuration, summaryOnly)
	}

	start := time.Now()
	res, err := next(ctx)
	a.resolverTime.Record(ctx, time.Since(start).Milliseconds(), metric.WithAttributes(attribute.String("resolver", fc.Field.ObjectDefinition.Name+"/"+fc.Field.Name)))
	return res, err
}
