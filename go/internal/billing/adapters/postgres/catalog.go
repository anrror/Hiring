package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	domain "github.com/anrror/Hiring/go/internal/billing/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
)

// ---- Plan catalog ----
//
// plans is a global commercial catalog (migration 0021): it is intentionally
// visible to every tenant and only migrations write it. ios_app has SELECT only.
// It is therefore read through the pool, not a tenant transaction.

func (s *Store) ListPlans(ctx context.Context) ([]domain.Plan, error) {
	rows, err := s.db.Pool().Query(ctx, `SELECT id, code, name, price_fen, seats, ai_hours, active_jobs, channels, features
		FROM plans ORDER BY price_fen ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Plan{}
	for rows.Next() {
		var p domain.Plan
		var featuresRaw []byte
		if err := rows.Scan(&p.ID, &p.Code, &p.Name, &p.PriceFen, &p.Seats, &p.AIHours, &p.ActiveJobs, &p.Channels, &featuresRaw); err != nil {
			return nil, err
		}
		if len(featuresRaw) > 0 {
			if err := json.Unmarshal(featuresRaw, &p.Features); err != nil {
				return nil, err
			}
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) FindPlan(ctx context.Context, id string) (*domain.Plan, error) {
	var p domain.Plan
	var featuresRaw []byte
	err := s.db.Pool().QueryRow(ctx, `SELECT id, code, name, price_fen, seats, ai_hours, active_jobs, channels, features
		FROM plans WHERE id=$1`, id).Scan(&p.ID, &p.Code, &p.Name, &p.PriceFen, &p.Seats, &p.AIHours, &p.ActiveJobs, &p.Channels, &featuresRaw)
	if pgadapter.IsNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(featuresRaw) > 0 {
		if err := json.Unmarshal(featuresRaw, &p.Features); err != nil {
			return nil, err
		}
	}
	return &p, nil
}

// ---- Subscription lookups and invoice period lookup ----

// FindActiveSubscription returns the tenant's active subscription or nil. The
// partial unique index (migration 0021) guarantees at most one row.
func (s *Store) FindActiveSubscription(ctx context.Context, tenantID string) (*domain.Subscription, error) {
	var id string
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		err := q.QueryRow(ctx, `SELECT id FROM subscriptions WHERE tenant_id=$1 AND status='active' LIMIT 1`, tenantID).Scan(&id)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if id == "" {
		return nil, nil
	}
	return s.FindSubscription(ctx, tenantID, id)
}

// FindInvoiceByPeriod returns the invoice for a tenant period, or nil. The
// unique index on the period makes period invoices idempotent.
func (s *Store) FindInvoiceByPeriod(ctx context.Context, tenantID string, periodStart, periodEnd time.Time) (*domain.Invoice, error) {
	var id string
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		err := q.QueryRow(ctx, `SELECT id FROM invoices WHERE tenant_id=$1 AND period_start=$2 AND period_end=$3`,
			tenantID, periodStart, periodEnd).Scan(&id)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if id == "" {
		return nil, nil
	}
	return s.FindInvoice(ctx, tenantID, id)
}

// ListInvoices returns the tenant's invoices, newest first.
func (s *Store) ListInvoices(ctx context.Context, tenantID string, limit int) ([]*domain.Invoice, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var ids []string
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		rows, err := q.Query(ctx, `SELECT id FROM invoices WHERE tenant_id=$1 ORDER BY period_start DESC LIMIT $2`, tenantID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	out := make([]*domain.Invoice, 0, len(ids))
	for _, id := range ids {
		inv, err := s.FindInvoice(ctx, tenantID, id)
		if err != nil {
			var ae *apperr.Error
			if errors.As(err, &ae) && ae.Code == "NOT_FOUND" {
				continue
			}
			return nil, err
		}
		out = append(out, inv)
	}
	return out, nil
}

// ListPaymentIntents returns the tenant's payment intents, newest first.
func (s *Store) ListPaymentIntents(ctx context.Context, tenantID string, limit int) ([]*domain.PaymentIntent, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var ids []string
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		rows, err := q.Query(ctx, `SELECT id FROM payment_intents WHERE tenant_id=$1 ORDER BY created_at DESC LIMIT $2`, tenantID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	out := make([]*domain.PaymentIntent, 0, len(ids))
	for _, id := range ids {
		p, err := s.FindPaymentIntent(ctx, tenantID, id)
		if err != nil {
			var ae *apperr.Error
			if errors.As(err, &ae) && ae.Code == "NOT_FOUND" {
				continue
			}
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}
