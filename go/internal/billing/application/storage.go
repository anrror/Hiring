package application

import (
	"context"
	"errors"
	"time"

	domain "github.com/anrror/Hiring/go/internal/billing/domain"
)

// BillingStore is the persistence port for subscriptions, invoices, payment
// intents and quota policies. The service keeps the in-memory default for
// tests/dev; production wires a durable adapter (see billing/adapters/postgres).
type BillingStore interface {
	SaveSubscription(ctx context.Context, tenantID string, s *domain.Subscription) error
	FindSubscription(ctx context.Context, tenantID, id string) (*domain.Subscription, error)
	ListSubscriptions(ctx context.Context, tenantID string) ([]*domain.Subscription, error)
	// FindActiveSubscription returns the tenant's active subscription, or nil
	// with no error when the tenant has none.
	FindActiveSubscription(ctx context.Context, tenantID string) (*domain.Subscription, error)
	SaveInvoice(ctx context.Context, tenantID string, inv *domain.Invoice) error
	FindInvoice(ctx context.Context, tenantID, id string) (*domain.Invoice, error)
	FindInvoiceByPeriod(ctx context.Context, tenantID string, periodStart, periodEnd time.Time) (*domain.Invoice, error)
	ListInvoices(ctx context.Context, tenantID string, limit int) ([]*domain.Invoice, error)
	SavePaymentIntent(ctx context.Context, tenantID string, p *domain.PaymentIntent) error
	FindPaymentIntent(ctx context.Context, tenantID, id string) (*domain.PaymentIntent, error)
	ListPaymentIntents(ctx context.Context, tenantID string, limit int) ([]*domain.PaymentIntent, error)
	// Payment is the immutable money record created when an intent is confirmed.
	// SavePayment returns ErrPaymentExists when the intent already has a payment
	// (the unique index on intent_id is the final guard).
	SavePayment(ctx context.Context, tenantID string, p *domain.Payment) error
	FindPayment(ctx context.Context, tenantID, id string) (*domain.Payment, error)
	// FindPaymentByIntent returns the payment recorded for an intent, or a
	// not-found error when the intent has not been confirmed.
	FindPaymentByIntent(ctx context.Context, tenantID, intentID string) (*domain.Payment, error)
	ListPayments(ctx context.Context, tenantID string, limit int) ([]*domain.Payment, error)
	// RefundedFen returns how much of a payment has already been refunded.
	RefundedFen(ctx context.Context, tenantID, paymentID string) (int64, error)
	// SaveRefund records a refund. Adapters lock the payment row and reject a
	// refund whose total would exceed the paid amount (ErrRefundExceedsPaid).
	SaveRefund(ctx context.Context, tenantID string, r *domain.Refund) error
	ListRefunds(ctx context.Context, tenantID string, limit int) ([]*domain.Refund, error)
	// Ledger is append-only; there is no update or delete.
	AppendLedger(ctx context.Context, tenantID string, e domain.LedgerEntry) error
	ListLedger(ctx context.Context, tenantID string, limit int) ([]domain.LedgerEntry, error)
	SetQuotaPolicy(ctx context.Context, tenantID string, policy QuotaPolicy) error
	GetQuotaPolicy(ctx context.Context, tenantID string) (*QuotaPolicy, error)
	// Plan catalog: commercial data managed by the platform; tenants read it.
	ListPlans(ctx context.Context) ([]domain.Plan, error)
	FindPlan(ctx context.Context, id string) (*domain.Plan, error)
}

// ErrUsageStoreMissing is returned when billing is constructed without a usage
// store (programming error).
var ErrUsageStoreMissing = errors.New("billing: usage store is required")
