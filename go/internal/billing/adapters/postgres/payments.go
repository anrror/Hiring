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

// Payment records: insert-only money evidence. payments has no update path,
// refunds and ledger_entries are append-only; migration 0027 grants ios_app
// SELECT+INSERT on all three (no UPDATE/DELETE), so even a bug in application
// code cannot rewrite the money trail.

func (s *Store) SavePayment(ctx context.Context, tenantID string, p *domain.Payment) error {
	if p == nil || p.TenantID() != tenantID {
		return domain.ErrInvalidInput
	}
	return s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO payments
			(id, tenant_id, invoice_id, intent_id, amount_fen, method, status, reference, created_by, created_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
			p.ID(), tenantID, p.InvoiceID(), p.IntentID(), p.AmountFen(), p.Method(), p.Status(), p.Reference(), p.CreatedBy(), p.CreatedAt())
		if pgadapter.IsUniqueViolation(err) {
			return domain.ErrPaymentExists
		}
		return err
	})
}

func (s *Store) FindPayment(ctx context.Context, tenantID, id string) (*domain.Payment, error) {
	var out *domain.Payment
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		var invoiceID, intentID, method, status string
		var reference, createdBy *string
		var amount int64
		var createdAt time.Time
		err := q.QueryRow(ctx, `SELECT invoice_id, intent_id, amount_fen, method, status, reference, created_by, created_at
			FROM payments WHERE id=$1 AND tenant_id=$2`, id, tenantID).
			Scan(&invoiceID, &intentID, &amount, &method, &status, &reference, &createdBy, &createdAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out = domain.RehydratePayment(id, tenantID, invoiceID, intentID, method, status, derefStr(reference), derefStr(createdBy), amount, createdAt)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, apperr.NotFound("payment not found")
	}
	return out, nil
}

func (s *Store) FindPaymentByIntent(ctx context.Context, tenantID, intentID string) (*domain.Payment, error) {
	var id string
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		err := q.QueryRow(ctx, `SELECT id FROM payments WHERE tenant_id=$1 AND intent_id=$2`, tenantID, intentID).Scan(&id)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if id == "" {
		return nil, apperr.NotFound("payment not found")
	}
	return s.FindPayment(ctx, tenantID, id)
}

func (s *Store) ListPayments(ctx context.Context, tenantID string, limit int) ([]*domain.Payment, error) {
	var out []*domain.Payment
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		rows, err := q.Query(ctx, `SELECT id, invoice_id, intent_id, amount_fen, method, status, reference, created_by, created_at
			FROM payments WHERE tenant_id=$1 ORDER BY created_at DESC, id DESC LIMIT $2`, tenantID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, invoiceID, intentID, method, status string
			var reference, createdBy *string
			var amount int64
			var createdAt time.Time
			if err := rows.Scan(&id, &invoiceID, &intentID, &amount, &method, &status, &reference, &createdBy, &createdAt); err != nil {
				return err
			}
			out = append(out, domain.RehydratePayment(id, tenantID, invoiceID, intentID, method, status, derefStr(reference), derefStr(createdBy), amount, createdAt))
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RefundedFen sums the refunds already recorded against a payment.
func (s *Store) RefundedFen(ctx context.Context, tenantID, paymentID string) (int64, error) {
	var total int64
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		return q.QueryRow(ctx, `SELECT COALESCE(SUM(amount_fen),0) FROM refunds WHERE tenant_id=$1 AND payment_id=$2`, tenantID, paymentID).Scan(&total)
	})
	return total, err
}

// SaveRefund serializes refunds for one payment with a transaction-scoped
// advisory lock, re-checks the remaining refundable amount under the lock, and
// inserts the refund. The lock is what makes two concurrent partial refunds
// unable to over-refund one payment.
//
// A row lock (SELECT ... FOR UPDATE) would need UPDATE privilege on payments;
// payments is deliberately insert-only for ios_app, so the lock keys on the
// payment id instead (hashtextextended) and leaves the ledger immutable.
func (s *Store) SaveRefund(ctx context.Context, tenantID string, r *domain.Refund) error {
	if r == nil || r.TenantID() != tenantID {
		return domain.ErrInvalidInput
	}
	return s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, tenantID+":"+r.PaymentID()); err != nil {
			return err
		}
		var paid int64
		err := q.QueryRow(ctx, `SELECT amount_fen FROM payments WHERE id=$1 AND tenant_id=$2`, r.PaymentID(), tenantID).Scan(&paid)
		if pgadapter.IsNoRows(err) {
			return apperr.NotFound("payment not found")
		}
		if err != nil {
			return err
		}
		var refunded int64
		if err := q.QueryRow(ctx, `SELECT COALESCE(SUM(amount_fen),0) FROM refunds WHERE tenant_id=$1 AND payment_id=$2`, tenantID, r.PaymentID()).Scan(&refunded); err != nil {
			return err
		}
		if refunded+r.AmountFen() > paid {
			return domain.ErrRefundExceedsPaid
		}
		_, err = q.Exec(ctx, `INSERT INTO refunds (id, tenant_id, payment_id, amount_fen, reason, created_by, created_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7)`,
			r.ID(), tenantID, r.PaymentID(), r.AmountFen(), nullableStr(r.Reason()), r.CreatedBy(), r.CreatedAt())
		return err
	})
}

func (s *Store) ListRefunds(ctx context.Context, tenantID string, limit int) ([]*domain.Refund, error) {
	var out []*domain.Refund
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		rows, err := q.Query(ctx, `SELECT id, payment_id, amount_fen, reason, created_by, created_at
			FROM refunds WHERE tenant_id=$1 ORDER BY created_at DESC, id DESC LIMIT $2`, tenantID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, paymentID string
			var amount int64
			var reason, createdBy *string
			var createdAt time.Time
			if err := rows.Scan(&id, &paymentID, &amount, &reason, &createdBy, &createdAt); err != nil {
				return err
			}
			out = append(out, domain.RehydrateRefund(id, tenantID, paymentID, amount, derefStr(reason), derefStr(createdBy), createdAt))
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) AppendLedger(ctx context.Context, tenantID string, e domain.LedgerEntry) error {
	if e.TenantID != tenantID {
		return domain.ErrInvalidInput
	}
	meta, err := json.Marshal(e.Metadata)
	if err != nil {
		return err
	}
	return s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO ledger_entries (id, tenant_id, entry_type, amount_fen, direction, reference, metadata, created_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb,$8)`,
			e.ID, tenantID, e.EntryType, e.AmountFen, e.Direction, nullableStr(e.Reference), string(meta), e.CreatedAt)
		return err
	})
}

func (s *Store) ListLedger(ctx context.Context, tenantID string, limit int) ([]domain.LedgerEntry, error) {
	out := []domain.LedgerEntry{}
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		rows, err := q.Query(ctx, `SELECT id, entry_type, amount_fen, direction, reference, metadata, created_at
			FROM ledger_entries WHERE tenant_id=$1 ORDER BY created_at DESC, id DESC LIMIT $2`, tenantID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			e := domain.LedgerEntry{TenantID: tenantID}
			var reference *string
			var meta []byte
			if err := rows.Scan(&e.ID, &e.EntryType, &e.AmountFen, &e.Direction, &reference, &meta, &e.CreatedAt); err != nil {
				return err
			}
			e.Reference = derefStr(reference)
			if len(meta) > 0 {
				if err := json.Unmarshal(meta, &e.Metadata); err != nil {
					return err
				}
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func nullableStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

var _ = errors.Is
