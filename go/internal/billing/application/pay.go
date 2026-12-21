package application

import (
	"context"
	"errors"
	"sort"
	"time"

	domain "github.com/anrror/Hiring/go/internal/billing/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
)

// Payment, refund and ledger use cases plus their tenant-scoped read model.
//
// Money is recorded in fen. Confirming a payment intent writes three records in
// one use case: the immutable payment row, a credit ledger entry, and the
// invoice becoming paid. A refund writes an append-only refund row plus a debit
// ledger entry; the sum of refunds against one payment can never exceed what
// was paid. There is no external gateway: these are internal ledger records,
// matching the Node product's "self-hosted" payment surface.

// PaymentView is the API representation of a recorded payment.
type PaymentView struct {
	ID        string    `json:"id"`
	InvoiceID string    `json:"invoice_id"`
	IntentID  string    `json:"intent_id"`
	AmountFen int64     `json:"amount_fen"`
	Method    string    `json:"method"`
	Status    string    `json:"status"`
	Reference string    `json:"reference,omitempty"`
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// RefundView is the API representation of a refund.
type RefundView struct {
	ID        string    `json:"id"`
	PaymentID string    `json:"payment_id"`
	AmountFen int64     `json:"amount_fen"`
	Reason    string    `json:"reason,omitempty"`
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// LedgerEntryView is the API representation of an accounting entry.
type LedgerEntryView struct {
	ID        string         `json:"id"`
	EntryType string         `json:"entry_type"`
	AmountFen int64          `json:"amount_fen"`
	Direction string         `json:"direction"`
	Reference string         `json:"reference,omitempty"`
	Metadata  map[string]any `json:"metadata"`
	CreatedAt time.Time      `json:"created_at"`
}

// PaymentLedgerView is the tenant's money trail: payment intents, payments,
// refunds and the ledger. It mirrors the Node product's GET /api/payments.
type PaymentLedgerView struct {
	Intents  []PaymentIntentView `json:"intents"`
	Payments []PaymentView       `json:"payments"`
	Refunds  []RefundView        `json:"refunds"`
	Ledger   []LedgerEntryView   `json:"ledger"`
}

func toPaymentView(p *domain.Payment) PaymentView {
	return PaymentView{ID: p.ID(), InvoiceID: p.InvoiceID(), IntentID: p.IntentID(), AmountFen: p.AmountFen(),
		Method: p.Method(), Status: p.Status(), Reference: p.Reference(), CreatedBy: p.CreatedBy(), CreatedAt: p.CreatedAt()}
}

func toRefundView(r *domain.Refund) RefundView {
	return RefundView{ID: r.ID(), PaymentID: r.PaymentID(), AmountFen: r.AmountFen(), Reason: r.Reason(),
		CreatedBy: r.CreatedBy(), CreatedAt: r.CreatedAt()}
}

func toLedgerEntryView(e domain.LedgerEntry) LedgerEntryView {
	meta := e.Metadata
	if meta == nil {
		meta = map[string]any{}
	}
	return LedgerEntryView{ID: e.ID, EntryType: e.EntryType, AmountFen: e.AmountFen, Direction: e.Direction,
		Reference: e.Reference, Metadata: meta, CreatedAt: e.CreatedAt}
}

// GetPayment returns one payment of the caller's tenant (admin or recruiter).
func (s *Service) GetPayment(ctx context.Context, id string) (*PaymentView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	if p, err := auth.From(ctx); err == nil && p.Machine {
		return nil, apperr.Forbidden("api keys cannot read payments")
	}
	var p *domain.Payment
	if s.store != nil {
		got, err := s.store.FindPayment(ctx, string(tid), id)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		p = got
	} else {
		s.mu.Lock()
		p = s.payments[id]
		s.mu.Unlock()
	}
	if p == nil || p.TenantID() != string(tid) {
		return nil, apperr.NotFound("payment not found")
	}
	v := toPaymentView(p)
	return &v, nil
}

// PaymentForIntent returns the payment created when the intent was confirmed,
// or a not-found error before confirmation.
func (s *Service) PaymentForIntent(ctx context.Context, intentID string) (*domain.Payment, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	if p, err := auth.From(ctx); err == nil && p.Machine {
		return nil, apperr.Forbidden("api keys cannot read payments")
	}
	if s.store != nil {
		return s.store.FindPaymentByIntent(ctx, string(tid), intentID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.payments {
		if p.TenantID() == string(tid) && p.IntentID() == intentID {
			return p, nil
		}
	}
	return nil, apperr.NotFound("payment not found")
}

// ListPaymentsLedger returns the tenant's intents, payments, refunds and
// ledger entries, newest first, bounded per list. Admins and recruiters only;
// observers, interviewers, auditors and machine keys are refused.
func (s *Service) ListPaymentsLedger(ctx context.Context, limit int) (*PaymentLedgerView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	if p, err := auth.From(ctx); err == nil && p.Machine {
		return nil, apperr.Forbidden("api keys cannot read payments")
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	tenantID := string(tid)
	view := &PaymentLedgerView{Intents: []PaymentIntentView{}, Payments: []PaymentView{},
		Refunds: []RefundView{}, Ledger: []LedgerEntryView{}}
	if s.store != nil {
		intents, err := s.store.ListPaymentIntents(ctx, tenantID, limit)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		for _, p := range intents {
			view.Intents = append(view.Intents, toPaymentIntentView(p))
		}
		payments, err := s.store.ListPayments(ctx, tenantID, limit)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		for _, p := range payments {
			view.Payments = append(view.Payments, toPaymentView(p))
		}
		refunds, err := s.store.ListRefunds(ctx, tenantID, limit)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		for _, r := range refunds {
			view.Refunds = append(view.Refunds, toRefundView(r))
		}
		entries, err := s.store.ListLedger(ctx, tenantID, limit)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		for _, e := range entries {
			view.Ledger = append(view.Ledger, toLedgerEntryView(e))
		}
		sortLedgerEntries(view.Ledger)
		return view, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.intents {
		if p.TenantID() == tenantID {
			view.Intents = append(view.Intents, toPaymentIntentView(p))
		}
	}
	for _, p := range s.payments {
		if p.TenantID() == tenantID {
			view.Payments = append(view.Payments, toPaymentView(p))
		}
	}
	for _, r := range s.refunds {
		if r.TenantID() == tenantID {
			view.Refunds = append(view.Refunds, toRefundView(r))
		}
	}
	for _, e := range s.ledger {
		if e.TenantID == tenantID {
			view.Ledger = append(view.Ledger, toLedgerEntryView(e))
		}
	}
	sortIntentsNewestFirst(view.Intents)
	sortPaymentsNewestFirst(view.Payments)
	sortRefundsNewestFirst(view.Refunds)
	sortLedgerEntries(view.Ledger)
	trimSlash(view, limit)
	return view, nil
}

func sortIntentsNewestFirst(rows []PaymentIntentView) {
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].CreatedAt.After(rows[j].CreatedAt) })
}

func sortPaymentsNewestFirst(rows []PaymentView) {
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].CreatedAt.After(rows[j].CreatedAt) })
}

func sortRefundsNewestFirst(rows []RefundView) {
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].CreatedAt.After(rows[j].CreatedAt) })
}

func sortLedgerEntries(rows []LedgerEntryView) {
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].CreatedAt.After(rows[j].CreatedAt) })
}

func trimSlash(view *PaymentLedgerView, limit int) {
	if len(view.Intents) > limit {
		view.Intents = view.Intents[:limit]
	}
	if len(view.Payments) > limit {
		view.Payments = view.Payments[:limit]
	}
	if len(view.Refunds) > limit {
		view.Refunds = view.Refunds[:limit]
	}
	if len(view.Ledger) > limit {
		view.Ledger = view.Ledger[:limit]
	}
}

// RefundPayment records a refund against a confirmed payment. Only tenant
// admins may refund (an internal finance action); the amount must be positive
// and may not exceed what remains un-refunded. A reason is optional and capped
// at 500 characters. A refund appends a debit ledger entry in the same use
// case; both writes commit or roll back together inside the caller's
// transaction (durable mode) or under the in-memory lock.
func (s *Service) RefundPayment(ctx context.Context, paymentID string, amountFen int64, reason string) (*RefundView, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin)
	if err != nil {
		return nil, err
	}
	if p.Machine {
		return nil, apperr.Forbidden("api keys cannot refund payments")
	}
	reason = truncateRunes(reason, 500)
	tenantID := string(tid)
	now := s.clock.Now()
	var pay *domain.Payment
	var refunded int64
	if s.store != nil {
		got, err := s.store.FindPayment(ctx, tenantID, paymentID)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		pay = got
		if pay == nil || pay.TenantID() != tenantID {
			return nil, apperr.NotFound("payment not found")
		}
		sum, err := s.store.RefundedFen(ctx, tenantID, paymentID)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		refunded = sum
	} else {
		s.mu.Lock()
		pay = s.payments[paymentID]
		if pay == nil || pay.TenantID() != tenantID {
			s.mu.Unlock()
			return nil, apperr.NotFound("payment not found")
		}
		for _, r := range s.refunds {
			if r.TenantID() == tenantID && r.PaymentID() == paymentID {
				refunded += r.AmountFen()
			}
		}
		s.mu.Unlock()
	}
	remaining := pay.AmountFen() - refunded
	if amountFen <= 0 {
		return nil, apperr.Invalid("refund amount must be positive")
	}
	if amountFen > remaining {
		return nil, apperr.New("REFUND_EXCEEDS_PAID", "refund amount exceeds the remaining paid amount", 400)
	}
	refund, err := domain.NewRefundBy(tenantID, paymentID, amountFen, remaining, reason, p.UserID, now)
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	entry, err := domain.NewLedgerEntry(tenantID, "refund", "debit", amountFen, paymentID,
		map[string]any{"refund_id": refund.ID(), "invoice_id": pay.InvoiceID()}, now)
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if s.store != nil {
		if err := s.store.SaveRefund(ctx, tenantID, refund); err != nil {
			return nil, mapStoreErr(err)
		}
		if err := s.store.AppendLedger(ctx, tenantID, entry); err != nil {
			return nil, mapStoreErr(err)
		}
		if err := s.publishBilling(ctx, tenantID, refund.Events()); err != nil {
			return nil, err
		}
		refund.ClearEvents()
		v := toRefundView(refund)
		return &v, nil
	}
	s.mu.Lock()
	// Re-check under the lock so two concurrent partial refunds cannot both
	// pass the remaining-amount check.
	var recheck int64
	for _, r := range s.refunds {
		if r.TenantID() == tenantID && r.PaymentID() == paymentID {
			recheck += r.AmountFen()
		}
	}
	if recheck+amountFen > pay.AmountFen() {
		s.mu.Unlock()
		return nil, apperr.New("REFUND_EXCEEDS_PAID", "refund amount exceeds the remaining paid amount", 400)
	}
	s.refunds[refund.ID()] = refund
	s.ledger[entry.ID] = entry
	s.mu.Unlock()
	if err := s.publishBilling(ctx, tenantID, refund.Events()); err != nil {
		// Roll back the in-memory writes so a failed event publication cannot
		// leave a refund or ledger entry behind (durable mode relies on the
		// caller's transaction rollback for the same guarantee).
		s.mu.Lock()
		delete(s.refunds, refund.ID())
		delete(s.ledger, entry.ID)
		s.mu.Unlock()
		return nil, err
	}
	refund.ClearEvents()
	v := toRefundView(refund)
	return &v, nil
}

// truncateRunes limits s to at most n runes without splitting a UTF-8 sequence.
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// recordPayment creates and persists the immutable payment row for a confirmed
// intent and appends the matching credit ledger entry. It is called from
// ConfirmPayment after the intent and invoice state transitions have passed.
func (s *Service) recordPayment(ctx context.Context, tenantID string, intent *domain.PaymentIntent, inv *domain.Invoice, actorID string) (*domain.Payment, error) {
	payment, err := domain.NewPayment(tenantID, inv.ID(), intent.ID(), intent.Method(), intent.AmountFen(), intent.Reference(), actorID, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	entry, err := domain.NewLedgerEntry(tenantID, "payment", "credit", intent.AmountFen(), payment.ID(),
		map[string]any{"invoice_id": inv.ID(), "payment_id": payment.ID()}, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if s.store != nil {
		if err := s.store.SavePayment(ctx, tenantID, payment); err != nil {
			if errors.Is(err, domain.ErrPaymentExists) {
				return nil, apperr.Conflict("payment for this intent already exists")
			}
			return nil, mapStoreErr(err)
		}
		if err := s.store.AppendLedger(ctx, tenantID, entry); err != nil {
			return nil, mapStoreErr(err)
		}
		return payment, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.payments {
		if existing.TenantID() == tenantID && existing.IntentID() == intent.ID() {
			return nil, apperr.Conflict("payment for this intent already exists")
		}
	}
	s.payments[payment.ID()] = payment
	s.ledger[entry.ID] = entry
	return payment, nil
}
