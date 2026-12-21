// Package application holds billing and metering use cases: usage ingestion,
// quota checks, invoice generation, payment confirmation and refunds. Amounts
// are always in minor currency units (fen); no floating-point money.
package application

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	domain "github.com/anrror/Hiring/go/internal/billing/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/ddd"
	"github.com/anrror/Hiring/go/internal/platform/events"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
)

// UsageStore is the metering port. Events are idempotent by idempotency key.
type UsageStore interface {
	Record(ctx context.Context, tenantID string, ev domain.UsageEvent) (bool, error)
	Sum(ctx context.Context, tenantID string, metric domain.UsageMetric, since, until time.Time) (float64, error)
}

// MemoryUsage is an in-memory metering store.
type MemoryUsage struct {
	mu     sync.RWMutex
	events []domain.UsageEvent
	keys   map[string]bool
}

func NewMemoryUsage() *MemoryUsage { return &MemoryUsage{keys: map[string]bool{}} }

func (m *MemoryUsage) Record(_ context.Context, tenantID string, ev domain.UsageEvent) (bool, error) {
	if err := domain.ValidateUsageEvent(ev); err != nil {
		return false, err
	}
	if ev.TenantID != tenantID {
		return false, errors.New("usage event tenant mismatch")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	key := tenantID + ":" + ev.IdempotencyKey
	if m.keys[key] {
		return false, nil
	}
	m.keys[key] = true
	ev.ID = idgen.New("use")
	m.events = append(m.events, ev)
	return true, nil
}

func (m *MemoryUsage) Sum(_ context.Context, tenantID string, metric domain.UsageMetric, since, until time.Time) (float64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var total float64
	for _, ev := range m.events {
		if ev.TenantID != tenantID || ev.Metric != metric {
			continue
		}
		if !since.IsZero() && ev.OccurredAt.Before(since) {
			continue
		}
		if !until.IsZero() && !ev.OccurredAt.Before(until) {
			continue
		}
		total += ev.Quantity
	}
	return total, nil
}

// QuotaPolicy is the tenant's AI-hour quota configuration.
type QuotaPolicy struct {
	IncludedHours float64 `json:"included_hours"`
	Mode          string  `json:"mode"` // soft | hard
}

// QuotaExceededError is returned when a hard quota blocks an AI operation.
type QuotaExceededError struct{ Used, Included float64 }

func (e *QuotaExceededError) Error() string { return "AI quota exceeded" }

// QuotaAuditor records platform quota changes in the tenant's audit chain.
type QuotaAuditor interface {
	RecordQuotaChange(ctx context.Context, tenantID, actorID string, includedHours float64, mode string) error
}

// Service provides billing and quota use cases.
type Service struct {
	usage    UsageStore
	store    BillingStore // nil => process-local maps (tests/dev)
	bus      events.Bus
	clock    clock.Clock
	mu       sync.Mutex
	subs     map[string]*domain.Subscription
	invoices map[string]*domain.Invoice
	intents  map[string]*domain.PaymentIntent
	payments map[string]*domain.Payment
	refunds  map[string]*domain.Refund
	ledger   map[string]domain.LedgerEntry
	policies map[string]QuotaPolicy
	auditor  QuotaAuditor
}

// WithQuotaAuditor enables audit recording of platform quota changes.
func (s *Service) WithQuotaAuditor(a QuotaAuditor) *Service {
	s.auditor = a
	return s
}

// WithEventBus enables publication of billing domain events (subscription,
// invoice, payment). The composition root wires the transactional outbox so the
// events reach the audit chain like every other context. Without it (isolated
// unit tests) aggregates keep their events un-published and they are dropped
// after a successful save.
func (s *Service) WithEventBus(b events.Bus) *Service {
	s.bus = b
	return s
}

// publishBilling sends the aggregate's pending events and clears them. A
// publish failure aborts the use case: when the caller runs inside the HTTP
// UnitOfWork the transaction rolls back, so no billing write can succeed
// without its audit event being recorded.
func (s *Service) publishBilling(ctx context.Context, tenantID string, evs []ddd.Event) error {
	if s.bus == nil {
		return nil
	}
	for _, ev := range evs {
		meta := auth.EventMetadata(ctx)
		if len(ev.Metadata) > 0 {
			merged := map[string]string{}
			for k, v := range meta {
				merged[k] = v
			}
			for k, v := range ev.Metadata {
				merged[k] = v
			}
			meta = merged
		}
		env := events.Envelope{TenantID: tenantID, Name: ev.Name, OccurredAt: ev.OccurredAt, Payload: ev.Payload, Metadata: meta}
		if err := s.bus.Publish(ctx, env); err != nil {
			return apperr.Internal(err)
		}
	}
	return nil
}

func NewService(usage UsageStore, clk clock.Clock) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	return &Service{usage: usage, clock: clk, subs: map[string]*domain.Subscription{}, invoices: map[string]*domain.Invoice{}, intents: map[string]*domain.PaymentIntent{},
		payments: map[string]*domain.Payment{}, refunds: map[string]*domain.Refund{}, ledger: map[string]domain.LedgerEntry{}, policies: map[string]QuotaPolicy{}}
}

// NewPersistentService builds a billing service backed by a durable store.
// Usage must be a durable UsageStore as well; the caller is responsible for
// passing matching adapters. The in-memory maps stay empty and are not used.
func NewPersistentService(usage UsageStore, store BillingStore, clk clock.Clock) *Service {
	svc := NewService(usage, clk)
	svc.store = store
	return svc
}

// RecordUsage ingests a metered event from an AI/media path. Tenant is explicit
// because callers are internal services after verifying the source tenant.
func (s *Service) RecordUsage(ctx context.Context, tenantID string, ev domain.UsageEvent) (bool, error) {
	ev.TenantID = tenantID
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = s.clock.Now()
	}
	// usage_events.id is a primary key with no database default. Callers do not
	// supply an event id, so the service assigns one; otherwise the second
	// distinct event would collide on the empty id (PostgreSQL only). The
	// in-memory store already generated one here.
	if ev.ID == "" {
		ev.ID = idgen.New("use")
	}
	return s.usage.Record(ctx, tenantID, ev)
}

// SetQuota configures the tenant's quota (admin only).
func (s *Service) SetQuota(ctx context.Context, policy QuotaPolicy) error {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin)
	if err != nil {
		return err
	}
	if policy.Mode != "soft" && policy.Mode != "hard" {
		return apperr.Invalid("mode must be soft or hard")
	}
	if policy.IncludedHours < 0 {
		return apperr.Invalid("included hours must be non-negative")
	}
	if s.store != nil {
		return s.store.SetQuotaPolicy(ctx, string(tid), policy)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.policies[string(tid)] = policy
	return nil
}

// CheckQuota enforces the tenant's AI-hour policy. In hard mode an exhausted
// quota returns a 402 application error before the AI operation runs.
func (s *Service) CheckQuota(ctx context.Context, tenantID string) error {
	var policy QuotaPolicy
	if s.store != nil {
		got, err := s.store.GetQuotaPolicy(ctx, tenantID)
		if err != nil {
			return apperr.Internal(err)
		}
		if got == nil {
			return nil
		}
		policy = *got
	} else {
		var ok bool
		s.mu.Lock()
		policy, ok = s.policies[tenantID]
		s.mu.Unlock()
		if !ok {
			return nil
		}
	}
	// Usage windows are half-open [since, until). Check quota as of now inclusive
	// by using now+1ns so an event recorded at the current instant counts.
	now := s.clock.Now().Add(time.Nanosecond)
	used, err := s.usage.Sum(ctx, tenantID, domain.MetricAIHours, time.Time{}, now)
	if err != nil {
		return apperr.Internal(err)
	}
	if policy.IncludedHours > 0 && used >= policy.IncludedHours && policy.Mode == "hard" {
		return &QuotaExceededError{Used: used, Included: policy.IncludedHours}
	}
	return nil
}

// AddUsageFromMinutes records AI hours from processed audio minutes.
func (s *Service) AddUsageFromMinutes(ctx context.Context, tenantID, refID string, minutes float64, idemKey string) (bool, error) {
	return s.RecordUsage(ctx, tenantID, domain.UsageEvent{
		Metric: domain.MetricAIHours, Quantity: minutes / 60, Unit: "hour", Source: "transcription",
		RefType: "session", RefID: refID, IdempotencyKey: idemKey, OccurredAt: s.clock.Now(),
	})
}

// CreateInvoice builds a period invoice from a subscription plan price plus AI
// overage. The plan is supplied by the caller (control-plane data). Amounts are
// in fen; overage is measured from the usage store for the billing period.
func (s *Service) CreateInvoice(ctx context.Context, periodStart, periodEnd time.Time, planPriceFen int64, includedHours int, overageUnitFen int64) (*domain.Invoice, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin)
	if err != nil {
		return nil, err
	}
	inv, err := domain.NewInvoice(string(tid), periodStart, periodEnd, 600, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if planPriceFen < 0 || includedHours < 0 || overageUnitFen < 0 {
		return nil, apperr.Invalid("billing parameters must be non-negative")
	}
	if err := inv.AddLine(domain.InvoiceLine{Description: "AI Hiring OS plan", Quantity: 1, UnitFen: planPriceFen, AmountFen: planPriceFen}, s.clock.Now()); err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	used, err := s.usage.Sum(ctx, string(tid), domain.MetricAIHours, periodStart, periodEnd)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	overage := used - float64(includedHours)
	if overage > 0 {
		// Round hours up to the nearest whole hour for billing determinism.
		whole := int64(overage)
		if overage > float64(whole) {
			whole++
		}
		if err := inv.AddLine(domain.InvoiceLine{Description: "AI hour overage", Quantity: float64(whole), UnitFen: overageUnitFen, AmountFen: whole * overageUnitFen}, s.clock.Now()); err != nil {
			return nil, apperr.Invalid(err.Error())
		}
	}
	if s.store != nil {
		if err := s.store.SaveInvoice(ctx, string(tid), inv); err != nil {
			return nil, apperr.Internal(err)
		}
		if err := s.publishBilling(ctx, string(tid), inv.Events()); err != nil {
			return nil, err
		}
		inv.ClearEvents()
		return inv, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invoices[inv.ID()] = inv
	if err := s.publishBilling(ctx, string(tid), inv.Events()); err != nil {
		return nil, err
	}
	inv.ClearEvents()
	return inv, nil
}

// CreatePaymentIntent opens a payment intent for the tenant's invoice. The
// amount must equal the invoice total.
func (s *Service) CreatePaymentIntent(ctx context.Context, invoiceID, method string) (*domain.PaymentIntent, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	var inv *domain.Invoice
	if s.store != nil {
		got, err := s.store.FindInvoice(ctx, string(tid), invoiceID)
		if err != nil {
			var ae *apperr.Error
			if errors.As(err, &ae) && ae.Code == "NOT_FOUND" {
				return nil, err
			}
			return nil, apperr.Internal(err)
		}
		inv = got
	} else {
		s.mu.Lock()
		inv = s.invoices[invoiceID]
		s.mu.Unlock()
	}
	if inv == nil || inv.TenantID() != string(tid) {
		return nil, apperr.NotFound("invoice not found")
	}
	if inv.Status() != domain.InvoiceOpen {
		return nil, apperr.Conflict("invoice is not open")
	}
	intent, err := domain.NewPaymentIntent(string(tid), invoiceID, method, inv.TotalFen(), s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if s.store != nil {
		if err := s.store.SavePaymentIntent(ctx, string(tid), intent); err != nil {
			return nil, apperr.Internal(err)
		}
		if err := s.publishBilling(ctx, string(tid), intent.Events()); err != nil {
			return nil, err
		}
		intent.ClearEvents()
		return intent, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.intents[intent.ID()] = intent
	if err := s.publishBilling(ctx, string(tid), intent.Events()); err != nil {
		return nil, err
	}
	intent.ClearEvents()
	return intent, nil
}

// ConfirmPayment records payment and closes the invoice. Only tenant admins may
// confirm internal ledger payment (no external gateway).
func (s *Service) ConfirmPayment(ctx context.Context, intentID, reference string) error {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin)
	if err != nil {
		return err
	}
	var intent *domain.PaymentIntent
	var inv *domain.Invoice
	if s.store != nil {
		got, err := s.store.FindPaymentIntent(ctx, string(tid), intentID)
		if err != nil {
			var ae *apperr.Error
			if errors.As(err, &ae) && ae.Code == "NOT_FOUND" {
				return err
			}
			return apperr.Internal(err)
		}
		intent = got
		gotInv, err := s.store.FindInvoice(ctx, string(tid), intent.InvoiceID())
		if err != nil {
			var ae *apperr.Error
			if errors.As(err, &ae) && ae.Code == "NOT_FOUND" {
				return apperr.NotFound("payment intent not found")
			}
			return apperr.Internal(err)
		}
		inv = gotInv
	} else {
		s.mu.Lock()
		intent = s.intents[intentID]
		if intent != nil {
			inv = s.invoices[intent.InvoiceID()]
		}
		s.mu.Unlock()
	}
	if intent == nil {
		return apperr.NotFound("payment intent not found")
	}
	if inv == nil || inv.TenantID() != string(tid) {
		return apperr.NotFound("payment intent not found")
	}
	if err := intent.Confirm(inv.TotalFen(), reference, s.clock.Now()); err != nil {
		return apperr.Conflict("payment amount or state mismatch")
	}
	if err := inv.MarkPaid(reference, s.clock.Now()); err != nil {
		return apperr.Conflict("invoice state mismatch")
	}
	if s.store != nil {
		if err := s.store.SavePaymentIntent(ctx, string(tid), intent); err != nil {
			return apperr.Internal(err)
		}
		if err := s.store.SaveInvoice(ctx, string(tid), inv); err != nil {
			return apperr.Internal(err)
		}
		if _, err := s.recordPayment(ctx, string(tid), intent, inv, p.UserID); err != nil {
			return err
		}
		if err := s.publishBilling(ctx, string(tid), intent.Events()); err != nil {
			return err
		}
		if err := s.publishBilling(ctx, string(tid), inv.Events()); err != nil {
			return err
		}
		intent.ClearEvents()
		inv.ClearEvents()
		return nil
	}
	if _, err := s.recordPayment(ctx, string(tid), intent, inv, p.UserID); err != nil {
		return err
	}
	s.mu.Lock()
	s.intents[intent.ID()] = intent
	s.invoices[inv.ID()] = inv
	s.mu.Unlock()
	if err := s.publishBilling(ctx, string(tid), intent.Events()); err != nil {
		return err
	}
	if err := s.publishBilling(ctx, string(tid), inv.Events()); err != nil {
		return err
	}
	intent.ClearEvents()
	inv.ClearEvents()
	return nil
}

// TenantUsageView is the control-plane usage snapshot for one tenant.
type TenantUsageView struct {
	TenantID string            `json:"tenant_id"`
	AIHours  float64           `json:"ai_hours"`
	ASRMin   float64           `json:"asr_minutes"`
	Tokens   float64           `json:"llm_tokens"`
	Seats    float64           `json:"seats"`
	Quota    *QuotaPolicy      `json:"quota,omitempty"`
	Period   map[string]string `json:"period,omitempty"`
}

// PlatformTenantUsage returns the usage and quota for a specific tenant. It is
// a platform-admin control-plane operation (auth.PlatformGuard). The queries
// still run inside the tenant's transaction, so tenant RLS remains in force;
// the platform admin does not receive a tenant-less read path.
func (s *Service) PlatformTenantUsage(ctx context.Context, tenantID string, since, until time.Time) (*TenantUsageView, error) {
	if _, err := auth.PlatformGuard(ctx); err != nil {
		return nil, err
	}
	if tenantID == "" {
		return nil, apperr.Invalid("tenant id is required")
	}
	metrics := []domain.UsageMetric{domain.MetricAIHours, domain.MetricASRMinutes, domain.MetricLLMTokens, domain.MetricSeats}
	values := make(map[domain.UsageMetric]float64, len(metrics))
	for _, m := range metrics {
		v, err := s.usage.Sum(ctx, tenantID, m, since, until)
		if err != nil {
			return nil, apperr.Internal(err)
		}
		values[m] = v
	}
	view := &TenantUsageView{TenantID: tenantID, AIHours: values[domain.MetricAIHours], ASRMin: values[domain.MetricASRMinutes],
		Tokens: values[domain.MetricLLMTokens], Seats: values[domain.MetricSeats]}
	if !since.IsZero() || !until.IsZero() {
		view.Period = map[string]string{}
		if !since.IsZero() {
			view.Period["since"] = since.UTC().Format(time.RFC3339)
		}
		if !until.IsZero() {
			view.Period["until"] = until.UTC().Format(time.RFC3339)
		}
	}
	if s.store != nil {
		policy, err := s.store.GetQuotaPolicy(ctx, tenantID)
		if err != nil {
			return nil, apperr.Internal(err)
		}
		view.Quota = policy
	} else {
		s.mu.Lock()
		if policy, ok := s.policies[tenantID]; ok {
			p := policy
			view.Quota = &p
		}
		s.mu.Unlock()
	}
	return view, nil
}

// PlatformSetTenantQuota configures a tenant's quota from the control plane.
// It requires a platform admin; the write itself runs under the tenant's
// transaction (tenant RLS), not a cross-tenant write path.
func (s *Service) PlatformSetTenantQuota(ctx context.Context, tenantID string, policy QuotaPolicy) error {
	if _, err := auth.PlatformGuard(ctx); err != nil {
		return err
	}
	if tenantID == "" {
		return apperr.Invalid("tenant id is required")
	}
	if policy.Mode != "soft" && policy.Mode != "hard" {
		return apperr.Invalid("mode must be soft or hard")
	}
	if policy.IncludedHours < 0 {
		return apperr.Invalid("included hours must be non-negative")
	}
	if s.store != nil {
		if err := s.store.SetQuotaPolicy(ctx, tenantID, policy); err != nil {
			return apperr.Internal(err)
		}
	} else {
		s.mu.Lock()
		s.policies[tenantID] = policy
		s.mu.Unlock()
	}
	if s.auditor != nil {
		p, _ := auth.PlatformGuard(ctx)
		meta := policy
		_ = s.auditor.RecordQuotaChange(ctx, tenantID, p.UserID, meta.IncludedHours, meta.Mode)
	}
	return nil
}

// Subscription and invoice accessors used by platform/tenant read models.
func (s *Service) SubscriptionsFor(tenantID string) []*domain.Subscription {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*domain.Subscription, 0)
	for _, sub := range s.subs {
		if sub.TenantID() == tenantID {
			out = append(out, sub)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID() < out[j].ID() })
	return out
}

// CreateSubscription starts a plan subscription for the caller's tenant
// (admin only). It is persisted when a durable store is configured. The plan
// must exist in the commercial catalog and the tenant must not already have an
// active subscription (a cancelled subscription is history, not a blocker).
func (s *Service) CreateSubscription(ctx context.Context, planID, cycle string) (*domain.Subscription, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin)
	if err != nil {
		return nil, err
	}
	if _, err := s.planFor(ctx, planID); err != nil {
		return nil, err
	}
	active, err := s.activeSubscription(ctx, string(tid))
	if err != nil {
		return nil, apperr.Internal(err)
	}
	if active != nil {
		return nil, apperr.Conflict("tenant already has an active subscription")
	}
	sub, err := domain.NewSubscription(string(tid), planID, cycle, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if s.store != nil {
		if err := s.store.SaveSubscription(ctx, string(tid), sub); err != nil {
			return nil, mapStoreErr(err)
		}
		if err := s.publishBilling(ctx, string(tid), sub.Events()); err != nil {
			return nil, err
		}
		sub.ClearEvents()
		return sub, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subs[sub.ID()] = sub
	if err := s.publishBilling(ctx, string(tid), sub.Events()); err != nil {
		return nil, err
	}
	sub.ClearEvents()
	return sub, nil
}

// CancelSubscription cancels an active subscription (admin only).
func (s *Service) CancelSubscription(ctx context.Context, id string) error {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin)
	if err != nil {
		return err
	}
	if s.store != nil {
		sub, err := s.store.FindSubscription(ctx, string(tid), id)
		if err != nil {
			var ae *apperr.Error
			if errors.As(err, &ae) && ae.Code == "NOT_FOUND" {
				return err
			}
			return apperr.Internal(err)
		}
		if sub == nil {
			return apperr.NotFound("subscription not found")
		}
		if err := sub.Cancel(s.clock.Now()); err != nil {
			return apperr.Conflict("subscription is not active")
		}
		if err := s.store.SaveSubscription(ctx, string(tid), sub); err != nil {
			return mapStoreErr(err)
		}
		if err := s.publishBilling(ctx, string(tid), sub.Events()); err != nil {
			return err
		}
		sub.ClearEvents()
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := s.subs[id]
	if sub == nil || sub.TenantID() != string(tid) {
		return apperr.NotFound("subscription not found")
	}
	if err := sub.Cancel(s.clock.Now()); err != nil {
		return apperr.Conflict("subscription is not active")
	}
	if err := s.publishBilling(ctx, string(tid), sub.Events()); err != nil {
		return err
	}
	sub.ClearEvents()
	return nil
}
