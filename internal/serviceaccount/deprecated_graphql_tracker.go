package serviceaccount

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nais/api/internal/leaderelection"
	"github.com/nais/api/internal/serviceaccount/serviceaccountsql"
	"github.com/sirupsen/logrus"
)

const (
	deprecatedGraphQLWindow = 48 * time.Hour
	usageFlushInterval      = time.Minute
	maxPendingUsage         = 10_000
)

type deprecatedUsageKey struct {
	accountID uuid.UUID
	field     string
}

// DeprecatedGraphQLTracker batches observations from one API replica.
type DeprecatedGraphQLTracker struct {
	db      *serviceaccountsql.Queries
	log     logrus.FieldLogger
	mu      sync.Mutex
	pending map[deprecatedUsageKey]time.Time
	dropped int
}

func NewDeprecatedGraphQLTracker(pool *pgxpool.Pool, log logrus.FieldLogger) *DeprecatedGraphQLTracker {
	return &DeprecatedGraphQLTracker{db: serviceaccountsql.New(pool), log: log, pending: make(map[deprecatedUsageKey]time.Time)}
}

func (t *DeprecatedGraphQLTracker) Observe(accountID uuid.UUID, field string) {
	t.add(deprecatedUsageKey{accountID, field}, time.Now())
}

func (t *DeprecatedGraphQLTracker) add(key deprecatedUsageKey, seenAt time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if previous, ok := t.pending[key]; ok {
		if seenAt.After(previous) {
			t.pending[key] = seenAt
		}
	} else if len(t.pending) < maxPendingUsage {
		t.pending[key] = seenAt
	} else {
		t.dropped++
	}
}

func (t *DeprecatedGraphQLTracker) Run(ctx context.Context) {
	ticker := time.NewTicker(usageFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			t.flush(ctx)
			if leaderelection.IsLeader() {
				t.prune(ctx)
			}
		case <-ctx.Done():
			// Attempt to persist the final batch on graceful shutdown.
			shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			t.flush(shutdownCtx)
			cancel()
			return
		}
	}
}

func (t *DeprecatedGraphQLTracker) flush(ctx context.Context) {
	t.mu.Lock()
	pending, dropped := t.pending, t.dropped
	t.pending, t.dropped = make(map[deprecatedUsageKey]time.Time), 0
	t.mu.Unlock()

	if dropped > 0 {
		t.log.WithField("dropped", dropped).Warn("deprecated GraphQL usage buffer full")
	}
	if len(pending) == 0 {
		return
	}
	params := serviceaccountsql.RecordDeprecatedGraphQLUsageParams{}
	cutoff := time.Now().Add(-deprecatedGraphQLWindow)
	for key, timestamp := range pending {
		if !timestamp.After(cutoff) {
			continue
		}
		params.AccountIds = append(params.AccountIds, key.accountID)
		params.Fields = append(params.Fields, key.field)
		params.SeenAt = append(params.SeenAt, pgtype.Timestamptz{Time: timestamp, Valid: true})
	}
	if len(params.Fields) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := t.db.RecordDeprecatedGraphQLUsage(ctx, params); err != nil {
		t.log.WithError(err).Warn("record deprecated GraphQL usage; will retry")
		for key, timestamp := range pending {
			if timestamp.After(cutoff) {
				t.add(key, timestamp)
			}
		}
	}
}

func (t *DeprecatedGraphQLTracker) prune(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := t.db.PruneDeprecatedGraphQLUsage(ctx, deprecationCutoff()); err != nil {
		t.log.WithError(err).Warn("prune deprecated GraphQL usage")
	}
}
