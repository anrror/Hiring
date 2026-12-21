package application

import (
	"context"
	"errors"
	"testing"
	"time"

	domain "github.com/anrror/Hiring/go/internal/billing/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
)

func platformCtx(user string) context.Context {
	ctx := context.Background()
	return auth.With(ctx, auth.Principal{UserID: user, PlatformAdmin: true, Role: auth.RoleAdmin})
}

// TestSubscriptionRequiresCatalogPlan verifies a tenant cannot subscribe to a
// plan that is not in the commercial catalog, and cannot stack a second active
// subscription. After cancelling, a new assignment is allowed.
func TestSubscriptionRequiresCatalogPlan(t *testing.T) {
	svc, _ := setup()
	admin := ctxFor("a1", "tnt_a", auth.RoleAdmin)
	var ae *apperr.Error
	if _, err := svc.CreateSubscription(admin, "plan_does_not_exist", "annual"); !errors.As(err, &ae) || ae.Code != "VALIDATION" {
		t.Fatalf("unknown plan err = %v, want VALIDATION", err)
	}
	sub, err := svc.CreateSubscription(admin, "plan-ai-business", "annual")
	if err != nil {
		t.Fatalf("subscribe to catalog plan: %v", err)
	}
	if sub.PlanID() != "plan-ai-business" || sub.Cycle() != "annual" {
		t.Fatalf("subscription = %+v", sub)
	}
	// Second active subscription is refused.
	if _, err := svc.CreateSubscription(admin, "plan-ai-team", "monthly"); !errors.As(err, &ae) || ae.Code != "CONFLICT" {
		t.Fatalf("second subscription err = %v, want CONFLICT", err)
	}
	// Cancel, then re-subscribe.
	if err := svc.CancelSubscription(admin, sub.ID()); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := svc.CreateSubscription(admin, "plan-ai-team", "monthly"); err != nil {
		t.Fatalf("resubscribe after cancel: %v", err)
	}
	// Cross-tenant cancel is NOT_FOUND.
	if err := svc.CancelSubscription(admin, sub.ID()); !errors.As(err, &ae) || ae.Code != "CONFLICT" {
		t.Fatalf("cancel cancelled subscription err = %v, want CONFLICT", err)
	}
	other := ctxFor("a2", "tnt_b", auth.RoleAdmin)
	if err := svc.CancelSubscription(other, "sub_missing"); !errors.As(err, &ae) || ae.Code != "NOT_FOUND" {
		t.Fatalf("missing subscription err = %v, want NOT_FOUND", err)
	}
}

// TestPlatformCatalogAndAssignment verifies commercial authority: tenants list
// the catalog but only a platform admin may assign/cancel a subscription or
// generate an invoice, and the invoice is priced from the catalog.
func TestPlatformCatalogAndAssignment(t *testing.T) {
	svc, usage := setup()
	rec := ctxFor("r1", "tnt_a", auth.RoleRecruiter)
	admin := ctxFor("a1", "tnt_a", auth.RoleAdmin)
	plat := platformCtx("ops-1")

	if _, err := svc.PlatformListPlans(rec); err == nil {
		t.Fatal("recruiter listed platform plans")
	}
	plans, err := svc.PlatformListPlans(plat)
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) != len(DefaultPlanCatalog) {
		t.Fatalf("plans = %d, want %d", len(plans), len(DefaultPlanCatalog))
	}
	var ae *apperr.Error
	if _, err := svc.PlatformAssignSubscription(rec, "tnt_a", "plan-ai-business", "annual"); !errors.As(err, &ae) || ae.Code != "FORBIDDEN" {
		t.Fatalf("recruiter assigned subscription err = %v, want FORBIDDEN", err)
	}
	if _, err := svc.PlatformAssignSubscription(plat, "tnt_a", "plan_nope", "annual"); !errors.As(err, &ae) || ae.Code != "VALIDATION" {
		t.Fatalf("platform assign unknown plan err = %v, want VALIDATION", err)
	}
	if _, err := svc.PlatformAssignSubscription(plat, "tnt_a", "plan-ai-business", "annual"); err != nil {
		t.Fatalf("platform assign: %v", err)
	}
	// A second assignment is refused.
	if _, err := svc.PlatformAssignSubscription(plat, "tnt_a", "plan-ai-team", "annual"); !errors.As(err, &ae) || ae.Code != "CONFLICT" {
		t.Fatalf("second assign err = %v, want CONFLICT", err)
	}
	// Platform generate invoice: annual plan price 9980000 fen; no AI usage.
	start, end := time.Unix(0, 0).UTC(), time.Unix(100000, 0).UTC()
	if _, err := svc.PlatformGenerateInvoice(admin, "tnt_a", start, end); !errors.As(err, &ae) || ae.Code != "FORBIDDEN" {
		t.Fatalf("tenant admin generated invoice err = %v, want FORBIDDEN", err)
	}
	// No active subscription for tenant B -> CONFLICT.
	if _, err := svc.PlatformGenerateInvoice(plat, "tnt_b", start, end); !errors.As(err, &ae) || ae.Code != "CONFLICT" {
		t.Fatalf("no subscription invoice err = %v, want CONFLICT", err)
	}
	inv, err := svc.PlatformGenerateInvoice(plat, "tnt_a", start, end)
	if err != nil {
		t.Fatalf("platform invoice: %v", err)
	}
	// plan-ai-business annual = 9980000 fen, tax 6% -> total = 9980000 + 598800.
	if inv.SubtotalFen() != 9980000 || inv.TaxFen() != 598800 || inv.TotalFen() != 10578800 {
		t.Fatalf("invoice totals = subtotal %d tax %d total %d", inv.SubtotalFen(), inv.TaxFen(), inv.TotalFen())
	}
	// Generating the same period again returns the same invoice (idempotent).
	again, err := svc.PlatformGenerateInvoice(plat, "tnt_a", start, end)
	if err != nil {
		t.Fatal(err)
	}
	if again.ID() != inv.ID() {
		t.Fatalf("period invoice regenerated: %s vs %s", again.ID(), inv.ID())
	}
	// Usage above the plan allowance adds overage hours priced at 120 CNY.
	if _, err := usage.Record(context.Background(), "tnt_a", domain.UsageEvent{
		TenantID: "tnt_a", Metric: domain.MetricAIHours, Quantity: 1050, Unit: "hour",
		IdempotencyKey: "overage-1", OccurredAt: time.Unix(50000, 0),
	}); err != nil {
		t.Fatal(err)
	}
	start2, end2 := time.Unix(200000, 0).UTC(), time.Unix(300000, 0).UTC()
	// Move usage into the new period so the invoice picks it up.
	if _, err := usage.Record(context.Background(), "tnt_a", domain.UsageEvent{
		TenantID: "tnt_a", Metric: domain.MetricAIHours, Quantity: 1100, Unit: "hour",
		IdempotencyKey: "overage-2", OccurredAt: time.Unix(250000, 0),
	}); err != nil {
		t.Fatal(err)
	}
	inv2, err := svc.PlatformGenerateInvoice(plat, "tnt_a", start2, end2)
	if err != nil {
		t.Fatal(err)
	}
	// 1100 - 1000 = 100 overage hours * 12000 fen = 1200000 fen.
	if inv2.SubtotalFen() != 9980000+1200000 {
		t.Fatalf("overage invoice subtotal = %d", inv2.SubtotalFen())
	}
	// Platform cancel subscription keeps history; a new assignment is allowed.
	subs := svc.SubscriptionsFor("tnt_a")
	if len(subs) == 0 {
		t.Fatal("subscription not stored")
	}
	if err := svc.PlatformCancelSubscription(plat, "tnt_a", subs[0].ID()); err != nil {
		t.Fatalf("platform cancel: %v", err)
	}
	if _, err := svc.PlatformAssignSubscription(plat, "tnt_a", "plan-ai-team", "annual"); err != nil {
		t.Fatalf("assign after cancel: %v", err)
	}
}
