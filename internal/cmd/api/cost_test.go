package api

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/nais/api/internal/cost/costsql"
	"github.com/nais/api/internal/cost/costupdater"
	"github.com/nais/api/internal/slug"
	"github.com/sirupsen/logrus"
	logrustest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/mock"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestCheckAndUpdateCostsTeamStatus(t *testing.T) {
	for _, tt := range []struct {
		status string
		teams  []slug.Slug
		err    error
	}{
		{status: "empty"},
		{status: "nonempty", teams: []slug.Slug{"team"}},
		{status: "unknown", err: errors.New("database unavailable")},
	} {
		t.Run(tt.status, func(t *testing.T) {
			ctx := t.Context()
			logger, hook := logrustest.NewNullLogger()
			querier := costsql.NewMockQuerier(t)
			querier.EXPECT().ListTeamSlugsForCostUpdater(mock.Anything).Return(tt.teams, tt.err).Once()
			if tt.status != "empty" {
				querier.EXPECT().LastCostDate(mock.Anything).Return(pgtype.Date{Time: time.Now(), Valid: true}, nil).Once()
			}
			updater := costupdater.NewCostUpdater(nil, querier, "test", logger)

			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			meter := provider.Meter("cost-test")
			gauge, err := meter.Int64Gauge("team_check")
			if err != nil {
				t.Fatal(err)
			}
			counter, err := meter.Int64Counter("runs")
			if err != nil {
				t.Fatal(err)
			}

			before := time.Now().Unix()
			checkAndUpdateCosts(ctx, updater, logger, gauge, counter)
			after := time.Now().Unix()

			var data metricdata.ResourceMetrics
			if err := reader.Collect(ctx, &data); err != nil {
				t.Fatal(err)
			}
			if len(data.ScopeMetrics) != 1 || len(data.ScopeMetrics[0].Metrics) != 1 {
				t.Fatalf("expected only the team check metric, got %v", data.ScopeMetrics)
			}
			m := data.ScopeMetrics[0].Metrics[0]
			points, ok := m.Data.(metricdata.Gauge[int64])
			if m.Name != "team_check" || !ok || len(points.DataPoints) != 1 {
				t.Fatalf("expected one team check gauge data point, got %v", m)
			}
			point := points.DataPoints[0]
			status, ok := point.Attributes.Value(attribute.Key("status"))
			if !ok || status.AsString() != tt.status || point.Value < before || point.Value > after {
				t.Errorf("expected status %q and current timestamp, got %v", tt.status, point)
			}
			for _, entry := range hook.AllEntries() {
				if entry.Level <= logrus.ErrorLevel && tt.err == nil {
					t.Errorf("unexpected error log: %s", entry.Message)
				}
				if entry.Level == logrus.ErrorLevel && entry.Data[logrus.ErrorKey] == tt.err && tt.err != nil {
					return
				}
			}
			if tt.err != nil {
				t.Error("expected team lookup error to be logged")
			}
		})
	}
}
