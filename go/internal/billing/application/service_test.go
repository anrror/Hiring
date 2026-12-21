package application

import (
	"context"
	"errors"
	"testing"
	"time"

	domain "github.com/anrror/Hiring/go/internal/billing/domain"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

func ctxFor(user, tenantID string, role auth.Role) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID(tenantID))
	return auth.With(ctx, auth.Principal{UserID: user, TenantID: tenant.ID(tenantID), Role: role})
}

func setup() (*Service, *MemoryUsage) {
	usage := NewMemoryUsage()
	return NewService(usage, clock.Fixed{T: time.Unix(1000, 0)}), usage
}

func TestUsageIdempotentAndQuota(t *testing.T) {
	svc, usage := setup()
	ctx := context.Background()
	if _, err := usage.Record(ctx, "tnt_a", domain.UsageEvent{TenantID: "tnt_a", Metric: domain.MetricAIHours, Quantity: 2, IdempotencyKey: "k1", OccurredAt: time.Unix(1000, 0)}); err != nil {
		t.Fatal(err)
	}
	dup, err := usage.Record(ctx, "tnt_a", domain.UsageEvent{TenantID: "tnt_a", Metric: domain.MetricAIHours, Quantity: 2, IdempotencyKey: "k1", OccurredAt: time.Unix(1000, 0)})
	if err != nil {
		t.Fatal(err)
	}
	if dup {
		t.Fatal("duplicate idempotency key must not record twice")
	}
	admin := ctxFor("a1", "tnt_a", auth.RoleAdmin)
	if err := svc.SetQuota(admin, QuotaPolicy{IncludedHours: 2, Mode: "hard"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckQuota(ctx, "tnt_a"); err == nil {
		t.Fatal("hard quota must block when used >= included")
	}
	if err := svc.SetQuota(admin, QuotaPolicy{IncludedHours: 5, Mode: "soft"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckQuota(ctx, "tnt_a"); err != nil {
		t.Fatalf("soft quota must allow: %v", err)
	}
}

func TestQuotaOnlyAdminCanSet(t *testing.T) {
	svc, _ := setup()
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	if err := svc.SetQuota(rec, QuotaPolicy{IncludedHours: 1, Mode: "hard"}); err == nil {
		t.Fatal("recruiter must not set quota")
	}
}

func TestAddUsageFromMinutes(t *testing.T) {
	svc, usage := setup()
	recorded, err := svc.AddUsageFromMinutes(context.Background(), "tnt_a", "int_1", 30, "idem-1")
	if err != nil || !recorded {
		t.Fatalf("record: recorded=%v err=%v", recorded, err)
	}
	hours, _ := usage.Sum(context.Background(), "tnt_a", domain.MetricAIHours, time.Time{}, time.Unix(2000, 0))
	if hours != 0.5 {
		t.Fatalf("hours = %v, want 0.5", hours)
	}
}

func TestInvoicePlanPlusOverageAndPayment(t *testing.T) {
	usage := NewMemoryUsage()
	svc := NewService(usage, clock.Fixed{T: time.Unix(1000, 0)})
	start, end := time.Unix(900, 0), time.Unix(1000, 0)
	// 15 seconds of audio -> 0.00416h? Use minutes: 90 minutes = 1.5h; included=1h -> overage 0.5h -> rounds to 1h.
	if _, err := usage.Record(context.Background(), "tnt_a", domain.UsageEvent{TenantID: "tnt_a", Metric: domain.MetricAIHours, Quantity: 1.5, IdempotencyKey: "h1", OccurredAt: time.Unix(950, 0)}); err != nil {
		t.Fatal(err)
	}
	admin := ctxFor("a1", "tnt_a", auth.RoleAdmin)
	inv, err := svc.CreateInvoice(admin, start, end, 100000, 1, 12000)
	if err != nil {
		t.Fatal(err)
	}
	// 1000 yuan plan + 1 hour overage at 120 yuan; 6% tax.
	if inv.SubtotalFen() != 112000 {
		t.Fatalf("subtotal = %d", inv.SubtotalFen())
	}
	if inv.TaxFen() != 6720 {
		t.Fatalf("tax = %d", inv.TaxFen())
	}
	intent, err := svc.CreatePaymentIntent(admin, inv.ID(), "bank_transfer")
	if err != nil {
		t.Fatal(err)
	}
	if intent.AmountFen() != inv.TotalFen() {
		t.Fatalf("intent amount %d != total %d", intent.AmountFen(), inv.TotalFen())
	}
	if err := svc.ConfirmPayment(admin, intent.ID(), "REF"); err != nil {
		t.Fatal(err)
	}
	var qe *QuotaExceededError
	_ = qe
}

func TestQuotaErrorType(t *testing.T) {
	svc, _ := setup()
	_ = svc
	var qe *QuotaExceededError
	qe = &QuotaExceededError{Used: 2, Included: 1}
	if !errors.Is(qe, qe) {
		t.Fatal("quota error should be usable as error")
	}
}
