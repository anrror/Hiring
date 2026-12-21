package application

import (
	"context"
	"errors"
	"time"

	domain "github.com/anrror/Hiring/go/internal/billing/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
)

// Billing views and tenant-scoped read models.
//
// A tenant admin/recruiter may read their own billing state, never change the
// commercial catalog. Platform admins manage the catalog, assignments and
// invoices from the control plane.

// BillingSummary is the tenant's billing overview for the current billing
// cycle: the active subscription and its plan, the AI-hour usage of the cycle
// and the most recent invoices.
type BillingSummary struct {
	TenantID        string            `json:"tenant_id"`
	PeriodStart     time.Time         `json:"period_start"`
	PeriodEnd       time.Time         `json:"period_end"`
	Subscription    *SubscriptionView `json:"subscription,omitempty"`
	Plan            *domain.Plan      `json:"plan,omitempty"`
	UsedAIHours     float64           `json:"used_ai_hours"`
	IncludedAIHours int               `json:"included_ai_hours"`
	Quota           *QuotaPolicy      `json:"quota,omitempty"`
	Invoices        []InvoiceView     `json:"invoices"`
}

// SubscriptionView is the API representation of a subscription.
type SubscriptionView struct {
	ID          string     `json:"id"`
	PlanID      string     `json:"plan_id"`
	Cycle       string     `json:"cycle"`
	Status      string     `json:"status"`
	StartedAt   time.Time  `json:"started_at"`
	CancelledAt *time.Time `json:"cancelled_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// InvoiceView is the API representation of an invoice.
type InvoiceView struct {
	ID          string               `json:"id"`
	PeriodStart time.Time            `json:"period_start"`
	PeriodEnd   time.Time            `json:"period_end"`
	Status      string               `json:"status"`
	Lines       []domain.InvoiceLine `json:"lines"`
	SubtotalFen int64                `json:"subtotal_fen"`
	TaxFen      int64                `json:"tax_fen"`
	TotalFen    int64                `json:"total_fen"`
	TaxRateBP   int                  `json:"tax_rate_bp"`
	PaidAt      *time.Time           `json:"paid_at,omitempty"`
	PaymentRef  string               `json:"payment_ref,omitempty"`
	CreatedAt   time.Time            `json:"created_at"`
}

// PaymentIntentView is the API representation of a payment intent.
type PaymentIntentView struct {
	ID          string     `json:"id"`
	InvoiceID   string     `json:"invoice_id"`
	AmountFen   int64      `json:"amount_fen"`
	Status      string     `json:"status"`
	Method      string     `json:"method,omitempty"`
	Reference   string     `json:"reference,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	ConfirmedAt *time.Time `json:"confirmed_at,omitempty"`
}

// CurrentCycle returns the UTC month containing now: [first day, next month).
func CurrentCycle(now time.Time) (start, end time.Time) {
	utc := now.UTC()
	start = time.Date(utc.Year(), utc.Month(), 1, 0, 0, 0, 0, time.UTC)
	end = start.AddDate(0, 1, 0)
	return start, end
}

func toSubscriptionView(s *domain.Subscription) *SubscriptionView {
	if s == nil {
		return nil
	}
	return &SubscriptionView{ID: s.ID(), PlanID: s.PlanID(), Cycle: s.Cycle(), Status: s.Status(),
		StartedAt: s.StartedAt(), CancelledAt: s.CancelledAt(), CreatedAt: s.CreatedAt()}
}

// ToInvoiceView exposes the safe invoice representation to the transport layer
// (the domain aggregate has no JSON tags; transport must not serialize it raw).
func ToInvoiceView(inv *domain.Invoice) InvoiceView { return toInvoiceView(inv) }

func toInvoiceView(inv *domain.Invoice) InvoiceView {
	return InvoiceView{
		ID: inv.ID(), PeriodStart: inv.PeriodStart(), PeriodEnd: inv.PeriodEnd(), Status: string(inv.Status()),
		Lines: inv.Lines(), SubtotalFen: inv.SubtotalFen(), TaxFen: inv.TaxFen(), TotalFen: inv.TotalFen(),
		TaxRateBP: inv.TaxRateBP(), PaidAt: inv.PaidAt(), PaymentRef: inv.PaymentRef(), CreatedAt: inv.CreatedAt(),
	}
}

func toPaymentIntentView(p *domain.PaymentIntent) PaymentIntentView {
	return PaymentIntentView{ID: p.ID(), InvoiceID: p.InvoiceID(), AmountFen: p.AmountFen(), Status: p.Status(),
		Method: p.Method(), Reference: p.Reference(), CreatedAt: p.CreatedAt(), ConfirmedAt: p.ConfirmedAt()}
}

// BillingSummary returns the caller tenant's billing overview. Admins and
// recruiters may read it (matching the Node product's billingSummary role
// rule); observers, interviewers and auditors may not.
func (s *Service) BillingSummary(ctx context.Context) (*BillingSummary, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	tenantID := string(tid)
	now := s.clock.Now()
	start, end := CurrentCycle(now)
	sub, err := s.activeSubscription(ctx, tenantID)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	view := &BillingSummary{TenantID: tenantID, PeriodStart: start, PeriodEnd: end, Subscription: toSubscriptionView(sub)}
	if sub != nil {
		plan, err := s.planFor(ctx, sub.PlanID())
		if err != nil {
			return nil, err
		}
		view.Plan = plan
		view.IncludedAIHours = plan.AIHours
	}
	used, err := s.usage.Sum(ctx, tenantID, domain.MetricAIHours, start, end)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	view.UsedAIHours = used
	if policy, err := s.quotaPolicy(ctx, tenantID); err == nil {
		view.Quota = policy
	} else {
		return nil, err
	}
	invoices, err := s.invoicesFor(ctx, tenantID, 12)
	if err != nil {
		return nil, err
	}
	view.Invoices = invoices
	return view, nil
}

func (s *Service) quotaPolicy(ctx context.Context, tenantID string) (*QuotaPolicy, error) {
	if s.store != nil {
		p, err := s.store.GetQuotaPolicy(ctx, tenantID)
		if err != nil {
			return nil, apperr.Internal(err)
		}
		return p, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.policies[tenantID]; ok {
		cp := p
		return &cp, nil
	}
	return nil, nil
}

func (s *Service) invoicesFor(ctx context.Context, tenantID string, limit int) ([]InvoiceView, error) {
	if s.store != nil {
		rows, err := s.store.ListInvoices(ctx, tenantID, limit)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		out := make([]InvoiceView, 0, len(rows))
		for _, inv := range rows {
			out = append(out, toInvoiceView(inv))
		}
		return out, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []InvoiceView{}
	for _, inv := range s.invoices {
		if inv.TenantID() != tenantID {
			continue
		}
		out = append(out, toInvoiceView(inv))
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// GetInvoice returns one invoice of the caller's tenant. Admins and recruiters
// may read; the invoice never leaves its tenant.
func (s *Service) GetInvoice(ctx context.Context, invoiceID string) (*InvoiceView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	inv, err := s.findInvoice(ctx, string(tid), invoiceID)
	if err != nil {
		return nil, err
	}
	v := toInvoiceView(inv)
	return &v, nil
}

func (s *Service) findInvoice(ctx context.Context, tenantID, invoiceID string) (*domain.Invoice, error) {
	if s.store != nil {
		inv, err := s.store.FindInvoice(ctx, tenantID, invoiceID)
		if err != nil {
			var ae *apperr.Error
			if errors.As(err, &ae) && ae.Code == "NOT_FOUND" {
				return nil, apperr.NotFound("invoice not found")
			}
			return nil, apperr.Internal(err)
		}
		return inv, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	inv := s.invoices[invoiceID]
	if inv == nil || inv.TenantID() != tenantID {
		return nil, apperr.NotFound("invoice not found")
	}
	return inv, nil
}

// ListPaymentIntents lists the tenant's payment intents (admins and
// recruiters), newest first. A tenant only ever sees its own payment records.
func (s *Service) ListPaymentIntents(ctx context.Context, limit int) ([]PaymentIntentView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	if s.store != nil {
		rows, err := s.store.ListPaymentIntents(ctx, string(tid), limit)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		out := make([]PaymentIntentView, 0, len(rows))
		for _, p := range rows {
			out = append(out, toPaymentIntentView(p))
		}
		return out, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []PaymentIntentView{}
	for _, p := range s.intents {
		if p.TenantID() != string(tid) {
			continue
		}
		out = append(out, toPaymentIntentView(p))
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// PlatformListInvoices lists a tenant's invoices from the control plane. The
// platform admin must verify the tenant through the Tenant context first (the
// HTTP layer does): invoices themselves still run inside the tenant's RLS
// transaction, so no tenant-less query path exists.
func (s *Service) PlatformListInvoices(ctx context.Context, tenantID string, limit int) ([]InvoiceView, error) {
	if _, err := auth.PlatformGuard(ctx); err != nil {
		return nil, err
	}
	if tenantID == "" {
		return nil, apperr.Invalid("tenant_id is required")
	}
	return s.invoicesFor(ctx, tenantID, limit)
}

// PlatformGetInvoice returns one invoice of the tenant named by the platform
// admin's route. The tenant id comes from the verified route parameter and is
// used as the RLS scope; the invoice must belong to it.
func (s *Service) PlatformGetInvoice(ctx context.Context, tenantID, invoiceID string) (*InvoiceView, error) {
	if _, err := auth.PlatformGuard(ctx); err != nil {
		return nil, err
	}
	if tenantID == "" {
		return nil, apperr.Invalid("tenant_id is required")
	}
	inv, err := s.findInvoice(ctx, tenantID, invoiceID)
	if err != nil {
		return nil, err
	}
	v := toInvoiceView(inv)
	return &v, nil
}

// PlatformMarkInvoicePaid records an internal-ledger payment for a tenant
// invoice from the control plane (Node markInvoicePaid). Only an open invoice
// can be marked; the invoice must belong to the named tenant.
func (s *Service) PlatformMarkInvoicePaid(ctx context.Context, tenantID, invoiceID, reference string) (*InvoiceView, error) {
	if _, err := auth.PlatformGuard(ctx); err != nil {
		return nil, err
	}
	if tenantID == "" || invoiceID == "" {
		return nil, apperr.Invalid("tenant and invoice are required")
	}
	inv, err := s.findInvoice(ctx, tenantID, invoiceID)
	if err != nil {
		return nil, err
	}
	if err := inv.MarkPaid(reference, s.clock.Now()); err != nil {
		return nil, apperr.Conflict("invoice is not open or payment reference is required")
	}
	if s.store != nil {
		if err := s.store.SaveInvoice(ctx, tenantID, inv); err != nil {
			return nil, mapStoreErr(err)
		}
	} else {
		s.mu.Lock()
		s.invoices[inv.ID()] = inv
		s.mu.Unlock()
	}
	if err := s.publishBilling(ctx, tenantID, inv.Events()); err != nil {
		return nil, err
	}
	inv.ClearEvents()
	v := toInvoiceView(inv)
	return &v, nil
}

// PlatformTenantBilling returns a tenant's subscription, plan, usage and
// invoices for the control plane (platform admin only). Tenant existence is
// verified by the HTTP layer through the Tenant application service.
func (s *Service) PlatformTenantBilling(ctx context.Context, tenantID string, now time.Time) (*BillingSummary, error) {
	if _, err := auth.PlatformGuard(ctx); err != nil {
		return nil, err
	}
	if tenantID == "" {
		return nil, apperr.Invalid("tenant_id is required")
	}
	start, end := CurrentCycle(now)
	sub, err := s.activeSubscription(ctx, tenantID)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	view := &BillingSummary{TenantID: tenantID, PeriodStart: start, PeriodEnd: end, Subscription: toSubscriptionView(sub)}
	if sub != nil {
		plan, err := s.planFor(ctx, sub.PlanID())
		if err != nil {
			return nil, err
		}
		view.Plan = plan
		view.IncludedAIHours = plan.AIHours
	}
	used, err := s.usage.Sum(ctx, tenantID, domain.MetricAIHours, start, end)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	view.UsedAIHours = used
	if policy, err := s.quotaPolicy(ctx, tenantID); err == nil {
		view.Quota = policy
	} else {
		return nil, err
	}
	invoices, err := s.invoicesFor(ctx, tenantID, 12)
	if err != nil {
		return nil, err
	}
	view.Invoices = invoices
	return view, nil
}
