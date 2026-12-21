// Package postgres implements the billing persistence ports on PostgreSQL with
// RLS-scoped tenant transactions. It holds both the BillingStore aggregate
// adapters and the durable UsageStore.
package postgres

import (
	"context"
	"encoding/json"
	"time"

	"github.com/anrror/Hiring/go/internal/billing/application"
	domain "github.com/anrror/Hiring/go/internal/billing/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
)

// Store persists subscriptions, invoices, payment intents and quota policies.
type Store struct{ db *pgadapter.DB }

func NewStore(db *pgadapter.DB) *Store { return &Store{db: db} }

// ---- Subscription ----

func (s *Store) SaveSubscription(ctx context.Context, tenantID string, sub *domain.Subscription) error {
	return s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		if sub.BaseVersion() <= 1 {
			_, err := q.Exec(ctx, `INSERT INTO subscriptions (id, tenant_id, plan_id, cycle, status, started_at, cancelled_at, version, created_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
				ON CONFLICT (id) DO UPDATE SET status=EXCLUDED.status, cancelled_at=EXCLUDED.cancelled_at, version=EXCLUDED.version`,
				sub.ID(), tenantID, sub.PlanID(), sub.Cycle(), sub.Status(), sub.StartedAt(), sub.CancelledAt(), sub.Version(), sub.CreatedAt())
			if pgadapter.IsUniqueViolation(err) {
				// uq_subscriptions_active_tenant: another request activated a
				// subscription for this tenant first.
				return domain.ErrSubscriptionExists
			}
			return err
		}
		tag, err := q.Exec(ctx, `UPDATE subscriptions SET status=$3, cancelled_at=$4, version=$5 WHERE id=$1 AND tenant_id=$2 AND version=$6`,
			sub.ID(), tenantID, sub.Status(), sub.CancelledAt(), sub.Version(), sub.BaseVersion())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrInvalidTransition
		}
		return nil
	})
}

func (s *Store) FindSubscription(ctx context.Context, tenantID, id string) (*domain.Subscription, error) {
	var out *domain.Subscription
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		var planID, cycle, status string
		var startedAt, createdAt time.Time
		var cancelledAt *time.Time
		var version int
		err := q.QueryRow(ctx, `SELECT plan_id, cycle, status, started_at, cancelled_at, version, created_at FROM subscriptions WHERE id=$1 AND tenant_id=$2`,
			id, tenantID).Scan(&planID, &cycle, &status, &startedAt, &cancelledAt, &version, &createdAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out = domain.RehydrateSubscription(id, tenantID, planID, cycle, status, startedAt, version)
		out.RestoreTimes(cancelledAt)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, apperr.NotFound("subscription not found")
	}
	return out, nil
}

func (s *Store) ListSubscriptions(ctx context.Context, tenantID string) ([]*domain.Subscription, error) {
	var out []*domain.Subscription
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		rows, err := q.Query(ctx, `SELECT id, plan_id, cycle, status, started_at, cancelled_at, version, created_at
			FROM subscriptions WHERE tenant_id=$1 ORDER BY created_at DESC`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, planID, cycle, status string
			var startedAt, createdAt time.Time
			var cancelledAt *time.Time
			var version int
			if err := rows.Scan(&id, &planID, &cycle, &status, &startedAt, &cancelledAt, &version, &createdAt); err != nil {
				return err
			}
			sub := domain.RehydrateSubscription(id, tenantID, planID, cycle, status, startedAt, version)
			sub.RestoreTimes(cancelledAt)
			out = append(out, sub)
		}
		return rows.Err()
	})
	return out, err
}

// ---- Invoice ----

func (s *Store) SaveInvoice(ctx context.Context, tenantID string, inv *domain.Invoice) error {
	linesJSON, err := json.Marshal(inv.Lines())
	if err != nil {
		return err
	}
	return s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		if inv.BaseVersion() <= 1 {
			_, err := q.Exec(ctx, `INSERT INTO invoices (id, tenant_id, period_start, period_end, status, lines, tax_rate_bp, paid_at, payment_ref, version, created_at, updated_at)
				VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7,$8,$9,$10,$11,$12)
				ON CONFLICT (id) DO UPDATE SET status=EXCLUDED.status, lines=EXCLUDED.lines, paid_at=EXCLUDED.paid_at,
				  payment_ref=EXCLUDED.payment_ref, version=EXCLUDED.version, updated_at=EXCLUDED.updated_at`,
				inv.ID(), tenantID, inv.PeriodStart(), inv.PeriodEnd(), string(inv.Status()), string(linesJSON), inv.TaxRateBP(),
				inv.PaidAt(), inv.PaymentRef(), inv.Version(), inv.CreatedAt(), inv.UpdatedAt())
			if pgadapter.IsUniqueViolation(err) {
				// uq_invoices_tenant_period: the period already has an invoice.
				return domain.ErrInvoiceExists
			}
			return err
		}
		tag, err := q.Exec(ctx, `UPDATE invoices SET status=$3, lines=$4::jsonb, paid_at=$5, payment_ref=$6, version=$7, updated_at=$8
			WHERE id=$1 AND tenant_id=$2 AND version=$9`,
			inv.ID(), tenantID, string(inv.Status()), string(linesJSON), inv.PaidAt(), inv.PaymentRef(), inv.Version(), inv.UpdatedAt(), inv.BaseVersion())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrInvalidTransition
		}
		return nil
	})
}

func (s *Store) FindInvoice(ctx context.Context, tenantID, id string) (*domain.Invoice, error) {
	var out *domain.Invoice
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		var periodStart, periodEnd, createdAt, updatedAt time.Time
		var status string
		var linesRaw []byte
		var taxRate, version int
		var paidAt *time.Time
		var paymentRef string
		err := q.QueryRow(ctx, `SELECT period_start, period_end, status, lines, tax_rate_bp, paid_at, payment_ref, version, created_at, updated_at
			FROM invoices WHERE id=$1 AND tenant_id=$2`, id, tenantID).
			Scan(&periodStart, &periodEnd, &status, &linesRaw, &taxRate, &paidAt, &paymentRef, &version, &createdAt, &updatedAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		var lines []domain.InvoiceLine
		if err := json.Unmarshal(linesRaw, &lines); err != nil {
			return err
		}
		out = domain.RehydrateInvoice(id, tenantID, periodStart, periodEnd, domain.InvoiceStatus(status), lines, taxRate, paidAt, paymentRef, version, createdAt, updatedAt)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, apperr.NotFound("invoice not found")
	}
	return out, nil
}

// ---- Payment intent ----

func (s *Store) SavePaymentIntent(ctx context.Context, tenantID string, p *domain.PaymentIntent) error {
	return s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		if p.BaseVersion() <= 1 {
			_, err := q.Exec(ctx, `INSERT INTO payment_intents (id, tenant_id, invoice_id, amount_fen, status, method, reference, created_by, created_at, confirmed_at, version)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
				ON CONFLICT (id) DO UPDATE SET status=EXCLUDED.status, reference=EXCLUDED.reference, confirmed_at=EXCLUDED.confirmed_at, version=EXCLUDED.version`,
				p.ID(), tenantID, p.InvoiceID(), p.AmountFen(), p.Status(), p.Method(), p.Reference(), "", p.CreatedAt(), p.ConfirmedAt(), p.Version())
			return err
		}
		tag, err := q.Exec(ctx, `UPDATE payment_intents SET status=$3, reference=$4, confirmed_at=$5, version=$6 WHERE id=$1 AND tenant_id=$2 AND version=$7`,
			p.ID(), tenantID, p.Status(), p.Reference(), p.ConfirmedAt(), p.Version(), p.BaseVersion())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrInvalidTransition
		}
		return nil
	})
}

func (s *Store) FindPaymentIntent(ctx context.Context, tenantID, id string) (*domain.PaymentIntent, error) {
	var out *domain.PaymentIntent
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		var invoiceID, status, method, reference string
		var amount int64
		var version int
		var createdAt time.Time
		var confirmedAt *time.Time
		err := q.QueryRow(ctx, `SELECT invoice_id, amount_fen, status, method, reference, created_at, confirmed_at, version
			FROM payment_intents WHERE id=$1 AND tenant_id=$2`, id, tenantID).
			Scan(&invoiceID, &amount, &status, &method, &reference, &createdAt, &confirmedAt, &version)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out = domain.RehydratePaymentIntent(id, tenantID, invoiceID, amount, status, method, reference, createdAt, confirmedAt, version)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, apperr.NotFound("payment intent not found")
	}
	return out, nil
}

// ---- Quota policy ----

func (s *Store) SetQuotaPolicy(ctx context.Context, tenantID string, policy application.QuotaPolicy) error {
	return s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO quota_policies (tenant_id, included_hours, mode, updated_at)
			VALUES ($1,$2,$3,now())
			ON CONFLICT (tenant_id) DO UPDATE SET included_hours=EXCLUDED.included_hours, mode=EXCLUDED.mode, updated_at=now()`,
			tenantID, policy.IncludedHours, policy.Mode)
		return err
	})
}

func (s *Store) GetQuotaPolicy(ctx context.Context, tenantID string) (*application.QuotaPolicy, error) {
	var out *application.QuotaPolicy
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		var p application.QuotaPolicy
		err := q.QueryRow(ctx, `SELECT included_hours, mode FROM quota_policies WHERE tenant_id=$1`, tenantID).Scan(&p.IncludedHours, &p.Mode)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out = &p
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

var _ application.BillingStore = (*Store)(nil)
