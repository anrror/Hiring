package application

import (
	"context"
	"errors"
	"strings"
	"time"

	domain "github.com/anrror/Hiring/go/internal/billing/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
)

// Plan catalog and platform-managed commercial state.
//
// Commercial decisions belong to the platform, not to a tenant: a tenant admin
// must not be able to grant their own tenant the most expensive plan or
// generate an invoice with an arbitrary amount. The Node product has the same
// boundary (subscription updates and invoice generation require
// is_platform_admin). The catalog below mirrors the Node PLAN_SEEDS; the
// migration seeds the same rows so PostgreSQL deployments do not depend on the
// Go constant.

// DefaultOverageUnitFen is the list price of one AI hour beyond the plan
// allowance, in fen (120 CNY, matching the Node OVERAGE_AI_HOUR constant).
const DefaultOverageUnitFen int64 = 12000

// DefaultPlanCatalog is the built-in commercial catalog used when no durable
// store is configured. It is identical to migration 0021's seed rows.
var DefaultPlanCatalog = []domain.Plan{
	{ID: "plan-ai-team", Code: "ai-team", Name: "AI Hiring OS · Team", PriceFen: 3980000, Seats: 10, AIHours: 300, Channels: 2,
		Features: []string{"AI Hiring Desk", "Job Intake Agent", "Candidate Brief", "Hiring Memory", "2 个 ATS 接入"}},
	{ID: "plan-ai-business", Code: "ai-business", Name: "AI Hiring OS · Business", PriceFen: 9980000, Seats: 25, AIHours: 1000, Channels: 5,
		Features: []string{"Team 全部能力", "多团队", "SSO 预留", "审计导出", "优先支持"}},
	{ID: "plan-ai-enterprise", Code: "ai-enterprise", Name: "AI Hiring OS · Enterprise", PriceFen: 25000000, Seats: 50, AIHours: 3000, Channels: 99,
		Features: []string{"Business 全部能力", "租户私有模型适配", "数据驻留", "专属 CSM/SLA"}},
	{ID: "plan-suite-starter", Code: "suite-starter", Name: "Recruiting Suite · Starter", PriceFen: 1980000, Seats: 5, AIHours: 100, ActiveJobs: 10, Channels: 2,
		Features: []string{"职位/发布/流程", "官网+微信+2 渠道", "面试证据", "3 个 Rubric"}},
	{ID: "plan-suite-team", Code: "suite-team", Name: "Recruiting Suite · Team", PriceFen: 6980000, Seats: 15, AIHours: 500, ActiveJobs: 30, Channels: 5,
		Features: []string{"Starter 全部能力", "Offer/审批", "面试安排", "工作流"}},
	{ID: "plan-suite-business", Code: "suite-business", Name: "Recruiting Suite · Business", PriceFen: 16980000, Seats: 40, AIHours: 2000, ActiveJobs: 0, Channels: 10,
		Features: []string{"Team 全部能力", "SSO/SCIM 预留", "审计导出", "招聘数据"}},
	{ID: "plan-suite-enterprise", Code: "suite-enterprise", Name: "Recruiting Suite · Enterprise", PriceFen: 40000000, Seats: 100, AIHours: 5000, ActiveJobs: 0, Channels: 99,
		Features: []string{"Business 全部能力", "数据驻留", "API/CSM/SLA"}},
}

func defaultPlan(id string) (*domain.Plan, bool) {
	for i := range DefaultPlanCatalog {
		if DefaultPlanCatalog[i].ID == id {
			p := DefaultPlanCatalog[i]
			return &p, true
		}
	}
	return nil, false
}

// planFor resolves a plan by id from the durable catalog when configured,
// otherwise from the built-in catalog.
func (s *Service) planFor(ctx context.Context, planID string) (*domain.Plan, error) {
	planID = strings.TrimSpace(planID)
	if planID == "" {
		return nil, apperr.Invalid("plan_id is required")
	}
	if s.store != nil {
		p, err := s.store.FindPlan(ctx, planID)
		if err != nil {
			return nil, apperr.Internal(err)
		}
		if p == nil {
			return nil, apperr.Invalid("unknown plan")
		}
		return p, nil
	}
	p, ok := defaultPlan(planID)
	if !ok {
		return nil, apperr.Invalid("unknown plan")
	}
	return p, nil
}

// listPlans loads the catalog: durable rows when present, otherwise the
// built-in catalog.
func (s *Service) listPlans(ctx context.Context) ([]domain.Plan, error) {
	if s.store != nil {
		plans, err := s.store.ListPlans(ctx)
		if err != nil {
			return nil, apperr.Internal(err)
		}
		return plans, nil
	}
	return append([]domain.Plan(nil), DefaultPlanCatalog...), nil
}

// PlatformListPlans returns the commercial plan catalog (platform admin only).
func (s *Service) PlatformListPlans(ctx context.Context) ([]domain.Plan, error) {
	if _, err := auth.PlatformGuard(ctx); err != nil {
		return nil, err
	}
	return s.listPlans(ctx)
}

// activeSubscription returns the tenant's active subscription, or nil.
func (s *Service) activeSubscription(ctx context.Context, tenantID string) (*domain.Subscription, error) {
	if s.store != nil {
		sub, err := s.store.FindActiveSubscription(ctx, tenantID)
		if err != nil {
			return nil, err
		}
		return sub, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sub := range s.subs {
		if sub.TenantID() == tenantID && sub.Status() == "active" {
			cp := *sub
			return &cp, nil
		}
	}
	return nil, nil
}

// PlatformAssignSubscription binds a tenant to a catalog plan (platform admin
// only). The plan must exist in the catalog and the tenant must not already
// have an active subscription; previous cancelled subscriptions are kept as
// history.
func (s *Service) PlatformAssignSubscription(ctx context.Context, tenantID, planID, cycle string) (*domain.Subscription, error) {
	if _, err := auth.PlatformGuard(ctx); err != nil {
		return nil, err
	}
	if strings.TrimSpace(tenantID) == "" {
		return nil, apperr.Invalid("tenant_id is required")
	}
	if _, err := s.planFor(ctx, planID); err != nil {
		return nil, err
	}
	active, err := s.activeSubscription(ctx, tenantID)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	if active != nil {
		return nil, apperr.Conflict("tenant already has an active subscription")
	}
	sub, err := domain.NewSubscription(tenantID, planID, cycle, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if s.store != nil {
		if err := s.store.SaveSubscription(ctx, tenantID, sub); err != nil {
			return nil, mapStoreErr(err)
		}
		if err := s.publishBilling(ctx, tenantID, sub.Events()); err != nil {
			return nil, err
		}
		sub.ClearEvents()
		return sub, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subs[sub.ID()] = sub
	if err := s.publishBilling(ctx, tenantID, sub.Events()); err != nil {
		return nil, err
	}
	sub.ClearEvents()
	return sub, nil
}

// PlatformCancelSubscription cancels a tenant's active subscription (platform
// admin only). The row is retained for history; a later assignment for the same
// tenant is allowed.
func (s *Service) PlatformCancelSubscription(ctx context.Context, tenantID, id string) error {
	if _, err := auth.PlatformGuard(ctx); err != nil {
		return err
	}
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(id) == "" {
		return apperr.Invalid("tenant and subscription are required")
	}
	if s.store != nil {
		sub, err := s.store.FindSubscription(ctx, tenantID, id)
		if err != nil {
			return mapStoreErr(err)
		}
		if sub == nil {
			return apperr.NotFound("subscription not found")
		}
		if err := sub.Cancel(s.clock.Now()); err != nil {
			return apperr.Conflict("subscription is not active")
		}
		if err := s.store.SaveSubscription(ctx, tenantID, sub); err != nil {
			return mapStoreErr(err)
		}
		if err := s.publishBilling(ctx, tenantID, sub.Events()); err != nil {
			return err
		}
		sub.ClearEvents()
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := s.subs[id]
	if sub == nil || sub.TenantID() != tenantID {
		return apperr.NotFound("subscription not found")
	}
	if err := sub.Cancel(s.clock.Now()); err != nil {
		return apperr.Conflict("subscription is not active")
	}
	if err := s.publishBilling(ctx, tenantID, sub.Events()); err != nil {
		return err
	}
	sub.ClearEvents()
	return nil
}

// PlatformGenerateInvoice creates the invoice for one tenant and billing period
// from its active subscription and the catalog plan, or returns the existing
// invoice when that period was already invoiced (idempotent, like the Node
// product's createCurrentInvoice). It is platform-admin only: the price comes
// from the catalog, never from the caller.
func (s *Service) PlatformGenerateInvoice(ctx context.Context, tenantID string, periodStart, periodEnd time.Time) (*domain.Invoice, error) {
	if _, err := auth.PlatformGuard(ctx); err != nil {
		return nil, err
	}
	if strings.TrimSpace(tenantID) == "" {
		return nil, apperr.Invalid("tenant_id is required")
	}
	if !periodEnd.After(periodStart) || periodStart.IsZero() || periodEnd.IsZero() {
		return nil, apperr.Invalid("invalid billing period")
	}
	sub, err := s.activeSubscription(ctx, tenantID)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	if sub == nil {
		return nil, apperr.Conflict("tenant has no active subscription")
	}
	plan, err := s.planFor(ctx, sub.PlanID())
	if err != nil {
		return nil, err
	}
	// Existing invoice for the period is returned as-is (period invoices are
	// idempotent; regenerating would change history).
	if s.store != nil {
		existing, err := s.store.FindInvoiceByPeriod(ctx, tenantID, periodStart, periodEnd)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		if existing != nil {
			return existing, nil
		}
	} else {
		s.mu.Lock()
		for _, inv := range s.invoices {
			if inv.TenantID() == tenantID && inv.PeriodStart().Equal(periodStart) && inv.PeriodEnd().Equal(periodEnd) {
				cp := *inv
				s.mu.Unlock()
				return &cp, nil
			}
		}
		s.mu.Unlock()
	}
	periodPrice := plan.PriceFen
	if sub.Cycle() == "monthly" {
		// The catalog price is annual; a monthly invoice bills one twelfth with
		// half-up rounding to the nearest fen.
		periodPrice = (plan.PriceFen + 6) / 12
	}
	inv, err := domain.NewInvoice(tenantID, periodStart, periodEnd, 600, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := inv.AddLine(domain.InvoiceLine{Description: plan.Name, Quantity: 1, UnitFen: periodPrice, AmountFen: periodPrice}, s.clock.Now()); err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	used, err := s.usage.Sum(ctx, tenantID, domain.MetricAIHours, periodStart, periodEnd)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	if overage := used - float64(plan.AIHours); overage > 0 {
		whole := int64(overage)
		if overage > float64(whole) {
			whole++
		}
		if err := inv.AddLine(domain.InvoiceLine{Description: "AI hour overage", Quantity: float64(whole), UnitFen: DefaultOverageUnitFen, AmountFen: whole * DefaultOverageUnitFen}, s.clock.Now()); err != nil {
			return nil, apperr.Invalid(err.Error())
		}
	}
	if s.store != nil {
		if err := s.store.SaveInvoice(ctx, tenantID, inv); err != nil {
			return nil, mapStoreErr(err)
		}
		if err := s.publishBilling(ctx, tenantID, inv.Events()); err != nil {
			return nil, err
		}
		inv.ClearEvents()
		return inv, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invoices[inv.ID()] = inv
	if err := s.publishBilling(ctx, tenantID, inv.Events()); err != nil {
		return nil, err
	}
	inv.ClearEvents()
	return inv, nil
}

func mapStoreErr(err error) error {
	if err == nil {
		return nil
	}
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae
	}
	if errors.Is(err, domain.ErrSubscriptionExists) {
		return apperr.Conflict("tenant already has an active subscription")
	}
	if errors.Is(err, domain.ErrInvoiceExists) {
		return apperr.Conflict("invoice for this period already exists")
	}
	if errors.Is(err, domain.ErrPaymentExists) {
		return apperr.Conflict("payment for this intent already exists")
	}
	if errors.Is(err, domain.ErrRefundExceedsPaid) {
		return apperr.Conflict("refund exceeds the paid amount")
	}
	return apperr.Internal(err)
}
