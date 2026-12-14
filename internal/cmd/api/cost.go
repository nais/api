package api

import (
	"context"
	"fmt"
	"time"

	"cloud.google.com/go/bigquery"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nais/api/internal/cost/costsql"
	"github.com/nais/api/internal/cost/costupdater"
	"github.com/nais/api/internal/leaderelection"
	"github.com/nais/api/internal/slug"
	"github.com/sirupsen/logrus"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const costUpdateSchedule = time.Hour

func costUpdater(ctx context.Context, pool *pgxpool.Pool, cfg *Config, log logrus.FieldLogger) error {
	if !cfg.Cost.ImportEnabled {
		log.Warningf(`cost import is not enabled. Enable by setting the "COST_DATA_IMPORT_ENABLED" environment variable to "true".`)
		return nil
	}

	if err := runCostUpdater(ctx, pool, cfg.Tenant, cfg.Cost.BigQueryProjectID, log.WithField("task", "cost_updater")); err != nil {
		log.WithError(err).Errorf("error in cost updater")
		return err
	}
	return nil
}

// runCostUpdater will create an instance of the cost updater, and update the costs on a schedule. This function will
// block until the context is cancelled, so it should be run in a goroutine.
func runCostUpdater(ctx context.Context, pool *pgxpool.Pool, tenant, bigQueryProjectID string, log logrus.FieldLogger) error {
	updater, err := getUpdater(ctx, pool, tenant, bigQueryProjectID, log)
	if err != nil {
		return fmt.Errorf("unable to set up and run cost updater: %w", err)
	}
	meter := otel.GetMeterProvider().Meter("nais_api_cost_updater")
	runsCounter, err := meter.Int64Counter("nais_api_cost_updater_runs", metric.WithDescription("Number of cost update runs"))
	if err != nil {
		return fmt.Errorf("creating cost updater runs counter: %w", err)
	}
	teamCheck, err := meter.Int64Gauge("nais_api_cost_updater_team_check_timestamp_seconds", metric.WithDescription("Unix timestamp of the last cost updater team check for each status."))
	if err != nil {
		return fmt.Errorf("creating cost updater team check gauge: %w", err)
	}

	for {
		if leaderelection.IsLeader() {
			checkAndUpdateCosts(ctx, updater, log, teamCheck, runsCounter)
		} else {
			log.Debug("not leader, skipping cost update run")
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(costUpdateSchedule):
		}
	}
}

func checkAndUpdateCosts(ctx context.Context, updater *costupdater.Updater, log logrus.FieldLogger, teamCheck metric.Int64Gauge, runsCounter metric.Int64Counter) {
	ctx, cancel := context.WithTimeout(ctx, time.Hour)
	defer cancel()

	teams, teamErr := updater.ListTeamSlugs(ctx)
	status := "nonempty"
	switch {
	case teamErr != nil:
		status = "unknown"
		log.WithError(teamErr).Error("unable to list teams for cost import")
	case len(teams) == 0:
		status = "empty"
	}
	teamCheck.Record(ctx, time.Now().Unix(), metric.WithAttributes(attribute.String("status", status)))

	if status == "empty" {
		log.Info("no teams, skipping cost import")
		return
	}

	if shouldUpdate, err := updater.ShouldUpdateCosts(ctx); err != nil {
		log.WithError(err).Error("unable to check if costs should be updated")
		return
	} else if !shouldUpdate {
		log.Info("no need to update costs yet")
		return
	}

	success := teamErr == nil && runCostUpdateJob(ctx, updater, log, teams)
	runsCounter.Add(ctx, 1, metric.WithAttributes(attribute.Bool("success", success)))
}

func runCostUpdateJob(ctx context.Context, updater *costupdater.Updater, log logrus.FieldLogger, teams []slug.Slug) (success bool) {
	log.Infof("start scheduled cost update run")
	start := time.Now()

	done := make(chan bool)
	defer close(done)

	ch := make(chan costsql.CostUpsertParams, costupdater.UpsertBatchSize*2)

	go func() {
		if err := updater.UpdateCosts(ctx, ch); err != nil {
			log.WithError(err).Errorf("failed to update costs")
			done <- false
		} else {
			done <- true
		}
	}()

	fetchSuccess := true
	if err := updater.FetchBigQueryData(ctx, ch, teams); err != nil {
		log.WithError(err).Errorf("failed to fetch bigquery data")
		fetchSuccess = false
	}
	close(ch)
	updateSuccess := <-done

	if err := updater.RefreshViews(ctx); err != nil {
		log.WithError(err).Errorf("unable to refresh cost team monthly or cost tenant monthly views")
	}

	log.WithField("duration", time.Since(start)).Infof("cost update run finished")
	return fetchSuccess && updateSuccess
}

// getBigQueryClient will return a new BigQuery client for the specified project
func getBigQueryClient(ctx context.Context, projectID string) (*bigquery.Client, error) {
	bigQueryClient, err := bigquery.NewClient(ctx, projectID)
	if err != nil {
		return nil, err
	}
	bigQueryClient.Location = "EU"
	return bigQueryClient, nil
}

// getBigQueryClient will return a new cost updater instance
func getUpdater(ctx context.Context, pool *pgxpool.Pool, tenant, bigQueryProjectID string, log logrus.FieldLogger) (*costupdater.Updater, error) {
	bigQueryClient, err := getBigQueryClient(ctx, bigQueryProjectID)
	if err != nil {
		return nil, err
	}

	return costupdater.NewCostUpdater(
		bigQueryClient,
		costsql.New(pool),
		tenant,
		log.WithField("subsystem", "cost_updater"),
	), nil
}
