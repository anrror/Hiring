package application

import (
	"context"
	"testing"
	"time"

	domain "github.com/anrror/Hiring/go/internal/billing/domain"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
)

type recorded struct {
	name       string
	tenantID   string
	metadata   map[string]string
	payload    map[string]any
	occurredAt time.Time
}

func recordEvents(bus *events.MemoryBus, out *[]recorded) {
	bus.Subscribe("*", func(_ context.Context, env events.Envelope) error {
		m, _ := env.Payload.(map[string]any)
		*out = append(*out, recorded{name: env.Name, tenantID: env.TenantID, metadata: env.Metadata, payload: m, occurredAt: env.OccurredAt})
		return nil
	})
}

// TestBillingPublishesDomainEvents verifies every billing aggregate emits its
// domain events onto the bus with actor attribution, so the audit chain records
// subscription, invoice and payment activity like every other context.
func TestBillingPublishesDomainEvents(t *testing.T) {
	bus := events.NewMemoryBus()
	var got []recorded
	recordEvents(bus, &got)
	usage := NewMemoryUsage()
	svc := NewService(usage, clock.Fixed{T: time.Unix(1000, 0)}).WithEventBus(bus)
	admin := ctxFor("a1", "tnt_a", auth.RoleAdmin)

	// Subscription created.
	sub, err := svc.CreateSubscription(admin, "plan-ai-business", "annual")
	if err != nil {
		t.Fatal(err)
	}
	// Invoice created + payment intent + payment confirmed.
	start, end := time.Unix(0, 0), time.Unix(100000, 0)
	inv, err := svc.CreateInvoice(admin, start, end, 100000, 1, 12000)
	if err != nil {
		t.Fatal(err)
	}
	intent, err := svc.CreatePaymentIntent(admin, inv.ID(), "bank_transfer")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ConfirmPayment(admin, intent.ID(), "REF-1"); err != nil {
		t.Fatal(err)
	}
	// Cancellation.
	if err := svc.CancelSubscription(admin, sub.ID()); err != nil {
		t.Fatal(err)
	}

	want := map[string]bool{
		"billing.subscription_created":   false,
		"billing.subscription_cancelled": false,
		"billing.invoice_created":        false,
		"billing.invoice_paid":           false,
		"billing.payment_intent_created": false,
		"billing.payment_confirmed":      false,
	}
	for i := range got {
		ev := got[i]
		if _, ok := want[ev.name]; ok {
			want[ev.name] = true
		}
		if ev.tenantID != "tnt_a" {
			t.Fatalf("event %s tenant = %q", ev.name, ev.tenantID)
		}
		if ev.metadata["actor_type"] != "user" || ev.metadata["actor_id"] != "a1" {
			t.Fatalf("event %s actor metadata = %v", ev.name, ev.metadata)
		}
	}
	for name, seen := range want {
		if !seen {
			t.Fatalf("missing event %s (got %v)", name, got)
		}
	}
}

// TestBillingPublishFailureFailsUseCase verifies an event failure aborts the
// use case: with a bus that rejects, the caller gets an error instead of a
// success whose audit trail was lost.
func TestBillingPublishFailureFailsUseCase(t *testing.T) {
	bus := events.NewMemoryBus()
	bus.Subscribe("*", func(_ context.Context, _ events.Envelope) error {
		return context.Canceled
	})
	usage := NewMemoryUsage()
	svc := NewService(usage, clock.Fixed{T: time.Unix(1000, 0)}).WithEventBus(bus)
	admin := ctxFor("a1", "tnt_a", auth.RoleAdmin)
	if _, err := svc.CreateSubscription(admin, "plan-ai-business", "annual"); err == nil {
		t.Fatal("subscription succeeded although its event publish failed")
	}
	// An invoice must not silently publish-fail either.
	if _, err := svc.CreateInvoice(admin, time.Unix(0, 0), time.Unix(1000, 0), 100000, 1, 12000); err == nil {
		t.Fatal("invoice succeeded although its event publish failed")
	}
}

// TestQuotaPolicyIsNotABillingEvent verifies quota policy changes do not emit
// domain events (they are audited directly through the QuotaAuditor port).
func TestNoDuplicateQuotaEvent(t *testing.T) {
	bus := events.NewMemoryBus()
	var got []recorded
	recordEvents(bus, &got)
	svc := NewService(NewMemoryUsage(), clock.Fixed{T: time.Unix(1000, 0)}).WithEventBus(bus)
	admin := ctxFor("a1", "tnt_a", auth.RoleAdmin)
	// SetQuota does not publish a domain event.
	if err := svc.SetQuota(admin, QuotaPolicy{IncludedHours: 2, Mode: "hard"}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("quota set published events: %v", got)
	}
	_ = domain.MetricAIHours
}
