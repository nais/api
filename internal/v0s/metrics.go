package v0s

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type queryPhaseMetricsKey struct{}

type queryPhaseMetrics struct {
	duration    metric.Float64Histogram
	summaryOnly bool
}

func WithQueryPhaseMetrics(ctx context.Context, duration metric.Float64Histogram, summaryOnly bool) context.Context {
	return context.WithValue(ctx, queryPhaseMetricsKey{}, &queryPhaseMetrics{duration: duration, summaryOnly: summaryOnly})
}

func StartQueryPhase(ctx context.Context, phase string) func() {
	m, _ := ctx.Value(queryPhaseMetricsKey{}).(*queryPhaseMetrics)
	if m == nil {
		return func() {}
	}
	start := time.Now()
	return func() {
		m.duration.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(
			attribute.String("phase", phase),
			attribute.Bool("summary_only", m.summaryOnly),
		))
	}
}
