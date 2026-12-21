// Package domain is the Billing bounded context: plans, subscriptions,
// invoices, payment intents, payments, refunds and the ledger. Values are in
// minor currency units (fen) internally to avoid floating-point money errors.
package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/ddd"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
)

var (
	ErrInvalidInput      = errors.New("billing: invalid input")
	ErrInvalidTransition = errors.New("billing: invalid transition")
	ErrAmountMismatch    = errors.New("billing: amount mismatch")
	// ErrPlanNotFound is reported when a subscription references a plan that is
	// not in the catalog. A plan is commercial data managed by the platform; a
	// tenant cannot invent one.
	ErrPlanNotFound = errors.New("billing: plan not found")
	// ErrSubscriptionExists is reported when the tenant already has an active
	// subscription. History (cancelled rows) stays; only one row is active.
	ErrSubscriptionExists = errors.New("billing: tenant already has an active subscription")
	// ErrInvoiceExists is reported when the tenant already has an invoice for
	// the same period. Period invoices are idempotent.
	ErrInvoiceExists = errors.New("billing: invoice for this period already exists")
	// ErrPaymentExists is reported when the payment intent already has a payment
	// row (a double-confirm race). The unique index on intent_id is the final
	// guard; the intent state check is the first one.
	ErrPaymentExists = errors.New("billing: payment for this intent already exists")
	// ErrRefundExceedsPaid is reported by the store when the sum of existing
	// refunds plus the new refund would exceed the payment amount.
	ErrRefundExceedsPaid = errors.New("billing: refund exceeds paid amount")
)

// Plan defines a commercial plan. AI hours are per billing period.
type Plan struct {
	ID         string
	Code       string
	Name       string
	PriceFen   int64
	Seats      int
	AIHours    int
	ActiveJobs int
	Channels   int
	Features   []string
}

// Subscription binds a tenant to a plan.
type Subscription struct {
	ddd.Aggregate
	id          string
	tenantID    string
	planID      string
	cycle       string
	status      string
	startedAt   time.Time
	renewsAt    *time.Time
	cancelledAt *time.Time
	createdAt   time.Time
}

func NewSubscription(tenantID, planID, cycle string, now time.Time) (*Subscription, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(planID) == "" {
		return nil, fmt.Errorf("%w: tenant and plan required", ErrInvalidInput)
	}
	if cycle != "monthly" && cycle != "annual" {
		return nil, fmt.Errorf("%w: cycle must be monthly or annual", ErrInvalidInput)
	}
	s := &Subscription{Aggregate: ddd.NewAggregate(), id: idgen.New("sub"), tenantID: tenantID, planID: planID,
		cycle: cycle, status: "active", startedAt: now, createdAt: now}
	s.Raise("billing.subscription_created", now, map[string]any{"subscription_id": s.id, "plan_id": planID})
	return s, nil
}

func RehydrateSubscription(id, tenantID, planID, cycle, status string, startedAt time.Time, version int) *Subscription {
	s := &Subscription{Aggregate: ddd.NewAggregate(), id: id, tenantID: tenantID, planID: planID, cycle: cycle, status: status, startedAt: startedAt}
	s.Restore(version)
	return s
}

// RehydrateSubscriptionFull restores the persisted timestamps as well. Cancel
// transitions set cancelledAt; storage round-trips it so a rehydrated
// subscription reports the same state.
func RehydrateSubscriptionFull(id, tenantID, planID, cycle, status string, startedAt time.Time, renewsAt, cancelledAt *time.Time, version int) *Subscription {
	s := RehydrateSubscription(id, tenantID, planID, cycle, status, startedAt, version)
	s.renewsAt = renewsAt
	s.cancelledAt = cancelledAt
	return s
}

func (s *Subscription) ID() string       { return s.id }
func (s *Subscription) TenantID() string { return s.tenantID }
func (s *Subscription) PlanID() string   { return s.planID }
func (s *Subscription) Cycle() string    { return s.cycle }
func (s *Subscription) Status() string   { return s.status }

// RestoreTimes re-applies the persisted cancellation timestamp without emitting
// an event. Rehydration must not fabricate domain events.
func (s *Subscription) RestoreTimes(cancelledAt *time.Time) { s.cancelledAt = cancelledAt }
func (s *Subscription) StartedAt() time.Time                { return s.startedAt }
func (s *Subscription) CancelledAt() *time.Time             { return s.cancelledAt }
func (s *Subscription) CreatedAt() time.Time                { return s.createdAt }

func (s *Subscription) Cancel(now time.Time) error {
	if s.status != "active" {
		return ErrInvalidTransition
	}
	s.status = "cancelled"
	s.cancelledAt = &now
	s.Raise("billing.subscription_cancelled", now, map[string]any{"subscription_id": s.id})
	return nil
}

// InvoiceStatus is the invoice lifecycle.
type InvoiceStatus string

const (
	InvoiceOpen InvoiceStatus = "open"
	InvoicePaid InvoiceStatus = "paid"
	InvoiceVoid InvoiceStatus = "void"
)

// InvoiceLine is one billable component.
type InvoiceLine struct {
	Description string
	Quantity    float64
	UnitFen     int64
	AmountFen   int64
	Metadata    map[string]any
}

// Invoice is the aggregate root for a billing period. Totals are derived from
// lines and tax; an adapter reloads from persisted lines, so totals are
// recomputed, never trusted from callers.
type Invoice struct {
	ddd.Aggregate
	id          string
	tenantID    string
	periodStart time.Time
	periodEnd   time.Time
	status      InvoiceStatus
	lines       []InvoiceLine
	taxRateBP   int // basis points: 600 = 6%
	paidAt      *time.Time
	paymentRef  string
	createdAt   time.Time
	updatedAt   time.Time
}

func NewInvoice(tenantID string, periodStart, periodEnd time.Time, taxRateBP int, now time.Time) (*Invoice, error) {
	if strings.TrimSpace(tenantID) == "" {
		return nil, fmt.Errorf("%w: tenant required", ErrInvalidInput)
	}
	if !periodEnd.After(periodStart) {
		return nil, fmt.Errorf("%w: invalid period", ErrInvalidInput)
	}
	if taxRateBP < 0 || taxRateBP > 10000 {
		return nil, fmt.Errorf("%w: invalid tax rate", ErrInvalidInput)
	}
	inv := &Invoice{Aggregate: ddd.NewAggregate(), id: idgen.New("inv"), tenantID: tenantID,
		periodStart: periodStart, periodEnd: periodEnd, status: InvoiceOpen, taxRateBP: taxRateBP,
		createdAt: now, updatedAt: now}
	inv.Raise("billing.invoice_created", now, map[string]any{"invoice_id": inv.id})
	return inv, nil
}

func (i *Invoice) ID() string             { return i.id }
func (i *Invoice) TenantID() string       { return i.tenantID }
func (i *Invoice) Status() InvoiceStatus  { return i.status }
func (i *Invoice) Lines() []InvoiceLine   { return append([]InvoiceLine(nil), i.lines...) }
func (i *Invoice) TaxRateBP() int         { return i.taxRateBP }
func (i *Invoice) PeriodStart() time.Time { return i.periodStart }
func (i *Invoice) PeriodEnd() time.Time   { return i.periodEnd }
func (i *Invoice) PaidAt() *time.Time     { return i.paidAt }
func (i *Invoice) PaymentRef() string     { return i.paymentRef }
func (i *Invoice) CreatedAt() time.Time   { return i.createdAt }
func (i *Invoice) UpdatedAt() time.Time   { return i.updatedAt }

// RehydrateInvoice restores a persisted invoice. Totals are recomputed from the
// stored lines by SubtotalFen/TaxFen; they are never trusted from storage.
func RehydrateInvoice(id, tenantID string, periodStart, periodEnd time.Time, status InvoiceStatus, lines []InvoiceLine, taxRateBP int, paidAt *time.Time, paymentRef string, version int, createdAt, updatedAt time.Time) *Invoice {
	inv := &Invoice{Aggregate: ddd.NewAggregate(), id: id, tenantID: tenantID, periodStart: periodStart, periodEnd: periodEnd,
		status: status, lines: append([]InvoiceLine(nil), lines...), taxRateBP: taxRateBP, paidAt: paidAt, paymentRef: paymentRef,
		createdAt: createdAt, updatedAt: updatedAt}
	inv.Restore(version)
	return inv
}

// MarkPaid closes an open invoice when its payment is confirmed. It is
// idempotent only in the sense that a paid invoice cannot be paid twice; the
// caller must confirm the amount against the invoice before calling this.
func (i *Invoice) MarkPaid(reference string, now time.Time) error {
	if i.status != InvoiceOpen {
		return ErrInvalidTransition
	}
	if strings.TrimSpace(reference) == "" {
		return fmt.Errorf("%w: payment reference required", ErrInvalidInput)
	}
	i.status = InvoicePaid
	i.paidAt = &now
	i.paymentRef = reference
	i.updatedAt = now
	i.Raise("billing.invoice_paid", now, map[string]any{"invoice_id": i.id, "reference": reference})
	return nil
}

// AddLine appends a line while the invoice is open. Negative amounts are not
// allowed for standard lines; credits/refunds are separate ledger entries.
func (i *Invoice) AddLine(line InvoiceLine, now time.Time) error {
	if i.status != InvoiceOpen {
		return ErrInvalidTransition
	}
	if strings.TrimSpace(line.Description) == "" || line.UnitFen < 0 || line.Quantity < 0 {
		return fmt.Errorf("%w: invalid line", ErrInvalidInput)
	}
	expected := int64(line.Quantity * float64(line.UnitFen))
	if line.AmountFen == 0 {
		line.AmountFen = expected
	}
	if line.AmountFen < 0 {
		return fmt.Errorf("%w: negative line amount", ErrInvalidInput)
	}
	i.lines = append(i.lines, line)
	i.updatedAt = now
	return nil
}

// SubtotalFen sums lines. Tax is rounded half-up to the nearest fen.
func (i *Invoice) SubtotalFen() int64 {
	var sum int64
	for _, l := range i.lines {
		sum += l.AmountFen
	}
	return sum
}

// TaxFen computes tax in fen: subtotal * bp / 10000 rounded half-up.
func (i *Invoice) TaxFen() int64 {
	sub := i.SubtotalFen()
	return (sub*int64(i.taxRateBP) + 5000) / 10000
}

// TotalFen is subtotal + tax.
func (i *Invoice) TotalFen() int64 { return i.SubtotalFen() + i.TaxFen() }

// PaymentIntent is an intent to pay an invoice. Confirming it records a payment
// and a ledger entry inside one transaction (adapter concern).
type PaymentIntent struct {
	ddd.Aggregate
	id          string
	tenantID    string
	invoiceID   string
	amountFen   int64
	status      string
	method      string
	reference   string
	createdAt   time.Time
	confirmedAt *time.Time
}

func NewPaymentIntent(tenantID, invoiceID, method string, amountFen int64, now time.Time) (*PaymentIntent, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(invoiceID) == "" {
		return nil, fmt.Errorf("%w: tenant and invoice required", ErrInvalidInput)
	}
	if amountFen <= 0 {
		return nil, fmt.Errorf("%w: amount must be positive", ErrInvalidInput)
	}
	p := &PaymentIntent{Aggregate: ddd.NewAggregate(), id: idgen.New("payint"), tenantID: tenantID,
		invoiceID: invoiceID, amountFen: amountFen, status: "open", method: method, createdAt: now}
	p.Raise("billing.payment_intent_created", now, map[string]any{"intent_id": p.id, "invoice_id": invoiceID})
	return p, nil
}

func (p *PaymentIntent) ID() string              { return p.id }
func (p *PaymentIntent) TenantID() string        { return p.tenantID }
func (p *PaymentIntent) InvoiceID() string       { return p.invoiceID }
func (p *PaymentIntent) Status() string          { return p.status }
func (p *PaymentIntent) AmountFen() int64        { return p.amountFen }
func (p *PaymentIntent) Method() string          { return p.method }
func (p *PaymentIntent) Reference() string       { return p.reference }
func (p *PaymentIntent) CreatedAt() time.Time    { return p.createdAt }
func (p *PaymentIntent) ConfirmedAt() *time.Time { return p.confirmedAt }

// RehydratePaymentIntent restores a persisted intent.
func RehydratePaymentIntent(id, tenantID, invoiceID string, amountFen int64, status, method, reference string, createdAt time.Time, confirmedAt *time.Time, version int) *PaymentIntent {
	p := &PaymentIntent{Aggregate: ddd.NewAggregate(), id: id, tenantID: tenantID, invoiceID: invoiceID, amountFen: amountFen, status: status,
		method: method, reference: reference, createdAt: createdAt, confirmedAt: confirmedAt}
	p.Restore(version)
	return p
}

// Confirm validates amount equality against the invoice and marks confirmed.
func (p *PaymentIntent) Confirm(expectedAmountFen int64, reference string, now time.Time) error {
	if p.status != "open" {
		return ErrInvalidTransition
	}
	if p.amountFen != expectedAmountFen {
		return fmt.Errorf("%w: intent %d vs invoice %d", ErrAmountMismatch, p.amountFen, expectedAmountFen)
	}
	p.status = "confirmed"
	p.reference = reference
	p.confirmedAt = &now
	p.Raise("billing.payment_confirmed", now, map[string]any{"intent_id": p.id, "amount_fen": p.amountFen})
	return nil
}

// Refund is a refund against a payment. Refunds cannot exceed the payment total;
// the application passes the remaining refundable amount as refundableFen so a
// series of partial refunds can never exceed what was paid.
type Refund struct {
	ddd.Aggregate
	id        string
	tenantID  string
	paymentID string
	amountFen int64
	reason    string
	createdBy string
	createdAt time.Time
}

// NewRefund builds a refund without an actor (older callers/tests).
func NewRefund(tenantID, paymentID string, amountFen, refundableFen int64, reason string, now time.Time) (*Refund, error) {
	return NewRefundBy(tenantID, paymentID, amountFen, refundableFen, reason, "", now)
}

// NewRefundBy builds a refund with the requesting user recorded as its creator.
func NewRefundBy(tenantID, paymentID string, amountFen, refundableFen int64, reason, createdBy string, now time.Time) (*Refund, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(paymentID) == "" {
		return nil, fmt.Errorf("%w: tenant and payment required", ErrInvalidInput)
	}
	if amountFen <= 0 || amountFen > refundableFen {
		return nil, fmt.Errorf("%w: refund amount out of range", ErrInvalidInput)
	}
	if len(reason) > 500 {
		return nil, fmt.Errorf("%w: refund reason too long", ErrInvalidInput)
	}
	r := &Refund{Aggregate: ddd.NewAggregate(), id: idgen.New("refund"), tenantID: tenantID, paymentID: paymentID,
		amountFen: amountFen, reason: reason, createdBy: createdBy, createdAt: now}
	r.Raise("billing.refund_created", now, map[string]any{"refund_id": r.id, "payment_id": paymentID, "amount_fen": amountFen})
	return r, nil
}

// RehydrateRefund restores a persisted refund without emitting events.
func RehydrateRefund(id, tenantID, paymentID string, amountFen int64, reason, createdBy string, createdAt time.Time) *Refund {
	r := &Refund{Aggregate: ddd.NewAggregate(), id: id, tenantID: tenantID, paymentID: paymentID,
		amountFen: amountFen, reason: reason, createdBy: createdBy, createdAt: createdAt}
	r.Restore(1)
	return r
}

func (r *Refund) ID() string           { return r.id }
func (r *Refund) TenantID() string     { return r.tenantID }
func (r *Refund) PaymentID() string    { return r.paymentID }
func (r *Refund) AmountFen() int64     { return r.amountFen }
func (r *Refund) Reason() string       { return r.reason }
func (r *Refund) CreatedBy() string    { return r.createdBy }
func (r *Refund) CreatedAt() time.Time { return r.createdAt }

// Payment records a confirmed payment for an invoice. It is immutable money
// evidence: one payment per payment intent (unique index on intent_id), with
// no update path. A payment row only exists after money was received.
type Payment struct {
	id        string
	tenantID  string
	invoiceID string
	intentID  string
	amountFen int64
	method    string
	status    string
	reference string
	createdBy string
	createdAt time.Time
}

// PaymentSucceeded is the only payment status; the table's CHECK constraint
// enforces the same set.
const PaymentSucceeded = "succeeded"

// NewPayment validates and creates the immutable payment record.
func NewPayment(tenantID, invoiceID, intentID, method string, amountFen int64, reference, createdBy string, now time.Time) (*Payment, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(invoiceID) == "" || strings.TrimSpace(intentID) == "" {
		return nil, fmt.Errorf("%w: tenant, invoice and intent are required", ErrInvalidInput)
	}
	if amountFen <= 0 {
		return nil, fmt.Errorf("%w: amount must be positive", ErrInvalidInput)
	}
	reference = strings.TrimSpace(reference)
	if reference == "" {
		return nil, fmt.Errorf("%w: payment reference is required", ErrInvalidInput)
	}
	if len(reference) > 200 {
		return nil, fmt.Errorf("%w: payment reference too long", ErrInvalidInput)
	}
	method = strings.TrimSpace(method)
	if method == "" {
		method = "bank_transfer"
	}
	p := &Payment{id: idgen.New("pay"), tenantID: tenantID, invoiceID: invoiceID, intentID: intentID,
		amountFen: amountFen, method: method, status: PaymentSucceeded, reference: reference,
		createdBy: createdBy, createdAt: now}
	return p, nil
}

// RehydratePayment restores a persisted payment.
func RehydratePayment(id, tenantID, invoiceID, intentID, method, status, reference, createdBy string, amountFen int64, createdAt time.Time) *Payment {
	return &Payment{id: id, tenantID: tenantID, invoiceID: invoiceID, intentID: intentID, amountFen: amountFen,
		method: method, status: status, reference: reference, createdBy: createdBy, createdAt: createdAt}
}

func (p *Payment) ID() string           { return p.id }
func (p *Payment) TenantID() string     { return p.tenantID }
func (p *Payment) InvoiceID() string    { return p.invoiceID }
func (p *Payment) IntentID() string     { return p.intentID }
func (p *Payment) AmountFen() int64     { return p.amountFen }
func (p *Payment) Method() string       { return p.method }
func (p *Payment) Status() string       { return p.status }
func (p *Payment) Reference() string    { return p.reference }
func (p *Payment) CreatedBy() string    { return p.createdBy }
func (p *Payment) CreatedAt() time.Time { return p.createdAt }

// LedgerEntry is an immutable accounting entry.
type LedgerEntry struct {
	ID        string
	TenantID  string
	EntryType string // payment | refund | invoice | adjustment
	AmountFen int64
	Direction string // credit | debit
	Reference string
	Metadata  map[string]any
	CreatedAt time.Time
}

// NewLedgerEntry validates an accounting entry. The table's CHECK constraints
// enforce the same entry types and directions.
func NewLedgerEntry(tenantID, entryType, direction string, amountFen int64, reference string, metadata map[string]any, now time.Time) (LedgerEntry, error) {
	if strings.TrimSpace(tenantID) == "" {
		return LedgerEntry{}, fmt.Errorf("%w: tenant required", ErrInvalidInput)
	}
	if amountFen <= 0 {
		return LedgerEntry{}, fmt.Errorf("%w: ledger amount must be positive", ErrInvalidInput)
	}
	switch entryType {
	case "payment", "refund", "invoice", "adjustment":
	default:
		return LedgerEntry{}, fmt.Errorf("%w: unknown ledger entry type %q", ErrInvalidInput, entryType)
	}
	switch direction {
	case "credit", "debit":
	default:
		return LedgerEntry{}, fmt.Errorf("%w: unknown ledger direction %q", ErrInvalidInput, direction)
	}
	if metadata == nil {
		metadata = map[string]any{}
	}
	return LedgerEntry{ID: idgen.New("led"), TenantID: tenantID, EntryType: entryType, AmountFen: amountFen,
		Direction: direction, Reference: reference, Metadata: metadata, CreatedAt: now}, nil
}

// UsageMetric enumerates metered metrics.
type UsageMetric string

const (
	MetricAIHours    UsageMetric = "ai_hours"
	MetricASRMinutes UsageMetric = "asr_minutes"
	MetricLLMTokens  UsageMetric = "llm_tokens"
	MetricSeats      UsageMetric = "seats"
)

// UsageEvent is one measured quantity. refID makes ingestion idempotent at the
// adapter level.
type UsageEvent struct {
	ID             string
	TenantID       string
	Metric         UsageMetric
	Quantity       float64
	Unit           string
	Source         string
	RefType        string
	RefID          string
	IdempotencyKey string
	OccurredAt     time.Time
}

// ValidateUsageEvent checks a metered event before it enters the store.
func ValidateUsageEvent(e UsageEvent) error {
	if strings.TrimSpace(e.TenantID) == "" {
		return fmt.Errorf("%w: tenant required", ErrInvalidInput)
	}
	if e.Quantity < 0 {
		return fmt.Errorf("%w: negative quantity", ErrInvalidInput)
	}
	switch e.Metric {
	case MetricAIHours, MetricASRMinutes, MetricLLMTokens, MetricSeats:
	default:
		return fmt.Errorf("%w: unknown metric", ErrInvalidInput)
	}
	if strings.TrimSpace(e.IdempotencyKey) == "" {
		return fmt.Errorf("%w: idempotency key required", ErrInvalidInput)
	}
	return nil
}
