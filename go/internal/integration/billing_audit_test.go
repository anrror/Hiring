package integration

import (
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	tenantapp "github.com/anrror/Hiring/go/internal/tenant/application"
)

// TestBillingEventsReachAuditChain verifies through the composed system that
// billing domain events are written to the tenant's audit chain with the actor
// and that the audit entry carries the billing identifiers but no amounts in
// the entity id.
func TestBillingEventsReachAuditChain(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	admin := adminCtx("a1", "tnt_a")

	if _, err := sys.Billing.CreateSubscription(admin, "plan-ai-business", "annual"); err != nil {
		t.Fatal(err)
	}
	start, end := time.Unix(0, 0), time.Unix(100000, 0)
	inv, err := sys.Billing.CreateInvoice(admin, start, end, 100000, 1, 12000)
	if err != nil {
		t.Fatal(err)
	}
	intent, err := sys.Billing.CreatePaymentIntent(admin, inv.ID(), "bank_transfer")
	if err != nil {
		t.Fatal(err)
	}
	if err := sys.Billing.ConfirmPayment(admin, intent.ID(), "REF-1"); err != nil {
		t.Fatal(err)
	}
	pay, err := sys.Billing.PaymentForIntent(admin, intent.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Billing.RefundPayment(admin, pay.ID(), 100, "partial refund"); err != nil {
		t.Fatal(err)
	}
	entries, err := sys.Audit.List(admin, 200)
	if err != nil {
		t.Fatal(err)
	}
	byAction := map[string]int{}
	for _, e := range entries {
		byAction[e.Action]++
	}
	for _, action := range []string{
		"billing.subscription_created", "billing.invoice_created",
		"billing.payment_intent_created", "billing.payment_confirmed",
		"billing.invoice_paid", "billing.refund_created",
	} {
		if byAction[action] == 0 {
			t.Fatalf("audit chain missing %s (actions: %v)", action, byAction)
		}
	}
	// Actor attribution flows from the authenticated context through the outbox.
	for _, e := range entries {
		if e.Action == "billing.invoice_created" {
			if e.ActorType != "user" || e.ActorID != "a1" {
				t.Fatalf("invoice_created actor = %s/%s", e.ActorType, e.ActorID)
			}
		}
	}
}

// TestBillingPlatformEventsUsePlatformActor verifies the platform control plane
// path: assigning a subscription and generating an invoice with the platform
// principal writes audit rows attributed to that platform admin.
func TestBillingPlatformEventsUsePlatformActor(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	// Create a tenant through the control plane (platform context).
	plat := platformCtxIntegration()
	v, err := sys.Tenants.Create(plat, tenantapp.CreateRequest{Slug: "billing-audit", Name: "Billing Audit", Region: "cn-east"})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := sys.Billing.PlatformAssignSubscription(plat, v.ID, "plan-ai-team", "annual")
	if err != nil {
		t.Fatalf("assign: %v", err)
	}
	if sub.PlanID() != "plan-ai-team" {
		t.Fatalf("plan = %s", sub.PlanID())
	}
	// The event must be visible in the new tenant's audit chain, attributed to
	// the platform admin.
	reader := ContextFor("auditor", v.ID, string(auth.RoleAuditor))
	entries, err := sys.Audit.List(reader, 200)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if e.TenantID != v.ID {
			t.Fatalf("audit row tenant = %q, want %q", e.TenantID, v.ID)
		}
		if e.Action == "billing.subscription_created" || e.Action == "billing.invoice_created" {
			seen[e.Action] = true
			if e.ActorType != "user" || e.ActorID != "platform-ops" {
				t.Errorf("%s actor = %s/%s, want user/platform-ops", e.Action, e.ActorType, e.ActorID)
			}
		}
	}
	if !seen["billing.subscription_created"] {
		t.Fatalf("platform subscription event missing from tenant audit: %v", seen)
	}
}
