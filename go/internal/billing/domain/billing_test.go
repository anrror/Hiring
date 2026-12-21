package domain

import (
	"errors"
	"testing"
	"time"
)

var t0 = time.Unix(1000, 0)

func TestInvoiceTotalsAndTax(t *testing.T) {
	inv, err := NewInvoice("tnt_a", t0, t0.Add(30*24*time.Hour), 600, t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := inv.AddLine(InvoiceLine{Description: "plan", Quantity: 1, UnitFen: 3980000, AmountFen: 3980000}, t0); err != nil {
		t.Fatal(err)
	}
	if err := inv.AddLine(InvoiceLine{Description: "ai overage", Quantity: 5, UnitFen: 12000, AmountFen: 60000}, t0); err != nil {
		t.Fatal(err)
	}
	if inv.SubtotalFen() != 4040000 {
		t.Fatalf("subtotal = %d", inv.SubtotalFen())
	}
	if inv.TaxFen() != 242400 {
		t.Fatalf("tax = %d, want 242400", inv.TaxFen())
	}
	if inv.TotalFen() != 4282400 {
		t.Fatalf("total = %d", inv.TotalFen())
	}
}

func TestInvoiceRejectsInvalidInput(t *testing.T) {
	if _, err := NewInvoice("", t0, t0.Add(time.Hour), 600, t0); err == nil {
		t.Fatal("missing tenant must fail")
	}
	if _, err := NewInvoice("tnt_a", t0, t0, 600, t0); err == nil {
		t.Fatal("zero period must fail")
	}
	if _, err := NewInvoice("tnt_a", t0, t0.Add(time.Hour), 20000, t0); err == nil {
		t.Fatal("tax > 100% must fail")
	}
	inv, _ := NewInvoice("tnt_a", t0, t0.Add(time.Hour), 600, t0)
	if err := inv.AddLine(InvoiceLine{Description: "", Quantity: 1, UnitFen: 100}, t0); err == nil {
		t.Fatal("empty description must fail")
	}
	if err := inv.AddLine(InvoiceLine{Description: "x", Quantity: 1, UnitFen: -5}, t0); err == nil {
		t.Fatal("negative unit price must fail")
	}
}

func TestPaymentIntentConfirmChecksAmount(t *testing.T) {
	p, err := NewPaymentIntent("tnt_a", "inv_1", "bank_transfer", 4282400, t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Confirm(4000000, "ref", t0); !errors.Is(err, ErrAmountMismatch) {
		t.Fatalf("err = %v, want ErrAmountMismatch", err)
	}
	if p.Status() != "open" {
		t.Fatal("failed confirm must not change status")
	}
	if err := p.Confirm(4282400, "ref", t0); err != nil {
		t.Fatal(err)
	}
	if err := p.Confirm(4282400, "ref", t0); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("double confirm err = %v", err)
	}
}

func TestRefundBounds(t *testing.T) {
	if _, err := NewRefund("tnt_a", "pay_1", 0, 1000, "", t0); err == nil {
		t.Fatal("zero refund must fail")
	}
	if _, err := NewRefund("tnt_a", "pay_1", 1001, 1000, "", t0); err == nil {
		t.Fatal("refund over payment must fail")
	}
	if _, err := NewRefund("tnt_a", "pay_1", 500, 1000, "partial", t0); err != nil {
		t.Fatal(err)
	}
}

func TestSubscriptionLifecycle(t *testing.T) {
	s, err := NewSubscription("tnt_a", "plan_1", "annual", t0)
	if err != nil {
		t.Fatal(err)
	}
	if s.Status() != "active" {
		t.Fatalf("status = %s", s.Status())
	}
	if err := s.Cancel(t0); err != nil {
		t.Fatal(err)
	}
	if err := s.Cancel(t0); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("err = %v", err)
	}
	if _, err := NewSubscription("tnt_a", "plan_1", "weekly", t0); err == nil {
		t.Fatal("invalid cycle must fail")
	}
}

func TestUsageEventValidation(t *testing.T) {
	ok := UsageEvent{TenantID: "tnt_a", Metric: MetricAIHours, Quantity: 1.5, IdempotencyKey: "k1", OccurredAt: t0}
	if err := ValidateUsageEvent(ok); err != nil {
		t.Fatalf("valid event rejected: %v", err)
	}
	bad := ok
	bad.IdempotencyKey = ""
	if err := ValidateUsageEvent(bad); err == nil {
		t.Fatal("missing idempotency key must fail")
	}
	bad = ok
	bad.Quantity = -1
	if err := ValidateUsageEvent(bad); err == nil {
		t.Fatal("negative quantity must fail")
	}
	bad = ok
	bad.Metric = "unknown"
	if err := ValidateUsageEvent(bad); err == nil {
		t.Fatal("unknown metric must fail")
	}
	bad = ok
	bad.TenantID = ""
	if err := ValidateUsageEvent(bad); err == nil {
		t.Fatal("missing tenant must fail")
	}
}
