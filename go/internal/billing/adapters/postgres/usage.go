package postgres

import (
	"context"
	"time"

	domain "github.com/anrror/Hiring/go/internal/billing/domain"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
)

// UsageStore is the durable metering store. Events are idempotent by
// (tenant_id, idempotency_key); the unique index makes a duplicate insert a
// no-op that returns recorded=false.
type UsageStore struct{ db *pgadapter.DB }

func NewUsageStore(db *pgadapter.DB) *UsageStore { return &UsageStore{db: db} }

func (s *UsageStore) Record(ctx context.Context, tenantID string, ev domain.UsageEvent) (bool, error) {
	if ev.TenantID != tenantID {
		return false, domain.ErrInvalidInput
	}
	if err := domain.ValidateUsageEvent(ev); err != nil {
		return false, err
	}
	// usage_events.id has no database default; generate one for direct store
	// callers that do not supply it (the service layer sets it as well).
	if ev.ID == "" {
		ev.ID = idgen.New("use")
	}
	recorded := false
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		tag, err := q.Exec(ctx, `INSERT INTO usage_events (id, tenant_id, metric, quantity, unit, source, ref_type, ref_id, idempotency_key, occurred_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
			ON CONFLICT (tenant_id, idempotency_key) DO NOTHING`,
			ev.ID, tenantID, string(ev.Metric), ev.Quantity, ev.Unit, ev.Source, ev.RefType, ev.RefID, ev.IdempotencyKey, ev.OccurredAt)
		if err != nil {
			return err
		}
		recorded = tag.RowsAffected() == 1
		return nil
	})
	if err != nil {
		return false, err
	}
	return recorded, nil
}

func (s *UsageStore) Sum(ctx context.Context, tenantID string, metric domain.UsageMetric, since, until time.Time) (float64, error) {
	var total float64
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		rows, err := q.Query(ctx, `SELECT COALESCE(SUM(quantity), 0) FROM usage_events
			WHERE tenant_id=$1 AND metric=$2 AND ($3::timestamptz IS NULL OR occurred_at >= $3) AND ($4::timestamptz IS NULL OR occurred_at < $4)`,
			tenantID, string(metric), nullableTime(since), nullableTime(until))
		if err != nil {
			return err
		}
		defer rows.Close()
		if rows.Next() {
			return rows.Scan(&total)
		}
		return rows.Err()
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

// nullableTime maps a zero time to NULL so the SQL predicates ignore that
// window bound. Passing zero as timestamptz would mean 0001-01-01, which is not
// the intent.
func nullableTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

var _ interface {
	Record(ctx context.Context, tenantID string, ev domain.UsageEvent) (bool, error)
	Sum(ctx context.Context, tenantID string, metric domain.UsageMetric, since, until time.Time) (float64, error)
} = (*UsageStore)(nil)
