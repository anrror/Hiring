package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
)

// TestPaymentRefundLedgerInMemory verifies the self-hosted money trail:
// confirming an intent records a payment and a credit ledger entry, a partial
// refund appends a refund and a debit entry, the refundable total can never be
// exceeded across several refunds, and the payment ledger read model returns
// the tenant's own records to admin/recruiter.
func TestPaymentRefundLedgerInMemory(t *testing.T) {
	usage := NewMemoryUsage()
	svc := NewService(usage, clock.Fixed{T: time.Unix(1_700_000_000, 0)})
	admin := ctxFor("a1", "tnt_a", auth.RoleAdmin)
	rec := ctxFor("r1", "tnt_a", auth.RoleRecruiter)
	start, end := time.Unix(1, 0), time.Unix(100000, 0)
	inv, err := svc.CreateInvoice(admin, start, end, 100000, 1, 12000)
	if err != nil {
		t.Fatal(err)
	}
	intent, err := svc.CreatePaymentIntent(rec, inv.ID(), "bank_transfer")
	if err != nil {
		t.Fatal(err)
	}
	// Before confirmation there is no payment for the intent.
	if _, err := svc.PaymentForIntent(rec, intent.ID()); err == nil {
		t.Fatal("payment exists before confirmation")
	}
	if err := svc.ConfirmPayment(admin, intent.ID(), "REF-1"); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	pay, err := svc.PaymentForIntent(rec, intent.ID())
	if err != nil {
		t.Fatalf("payment for intent: %v", err)
	}
	if pay.AmountFen() != inv.TotalFen() || pay.InvoiceID() != inv.ID() || pay.Status() != "succeeded" ||
		pay.Reference() != "REF-1" || pay.CreatedBy() != "a1" {
		t.Fatalf("payment = %+v", pay)
	}
	// The ledger read model shows the intent, payment and one credit entry.
	ledger, err := svc.ListPaymentsLedger(admin, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger.Intents) != 1 || len(ledger.Payments) != 1 || len(ledger.Refunds) != 0 || len(ledger.Ledger) != 1 {
		t.Fatalf("ledger = intents %d payments %d refunds %d entries %d", len(ledger.Intents), len(ledger.Payments), len(ledger.Refunds), len(ledger.Ledger))
	}
	credit := ledger.Ledger[0]
	if credit.EntryType != "payment" || credit.Direction != "credit" || credit.AmountFen != pay.AmountFen() || credit.Reference != pay.ID() {
		t.Fatalf("credit entry = %+v", credit)
	}
	// The recruiter may read, an observer/auditor may not, and a machine may not.
	if _, err := svc.ListPaymentsLedger(rec, 100); err != nil {
		t.Fatalf("recruiter ledger: %v", err)
	}
	for _, role := range []auth.Role{auth.RoleObserver, auth.RoleInterviewer, auth.RoleAuditor} {
		if _, err := svc.ListPaymentsLedger(ctxFor("u", "tnt_a", role), 100); err == nil {
			t.Fatalf("%s read payments", role)
		}
	}
	machineCtx := ctxFor("apikey:k1", "tnt_a", auth.RoleRecruiter)
	machineCtx = auth.With(machineCtx, auth.Principal{UserID: "apikey:k1", TenantID: "tnt_a", Role: auth.RoleRecruiter, Machine: true})
	if _, err := svc.ListPaymentsLedger(machineCtx, 100); err == nil {
		t.Fatal("machine read payments")
	}
	// Refund validation: only admin, positive, within remaining.
	var ae *apperr.Error
	if _, err := svc.RefundPayment(rec, pay.ID(), 100, "r"); err == nil {
		t.Fatal("recruiter refunded")
	}
	if _, err := svc.RefundPayment(admin, pay.ID(), 0, ""); !errors.As(err, &ae) || ae.HTTPStatus != 400 {
		t.Fatalf("zero refund err = %v", err)
	}
	// Partial refund of 1000 then another 1000; a third that would exceed the
	// total is refused.
	r1, err := svc.RefundPayment(admin, pay.ID(), 1000, "部分退款")
	if err != nil {
		t.Fatalf("refund 1: %v", err)
	}
	if r1.AmountFen != 1000 || r1.PaymentID != pay.ID() || r1.Reason != "部分退款" || r1.CreatedBy != "a1" {
		t.Fatalf("refund 1 = %+v", r1)
	}
	if _, err := svc.RefundPayment(admin, pay.ID(), 1000, ""); err != nil {
		t.Fatalf("refund 2: %v", err)
	}
	over := pay.AmountFen() - 2000 + 1
	if _, err := svc.RefundPayment(admin, pay.ID(), over, ""); !errors.As(err, &ae) || ae.Code != "REFUND_EXCEEDS_PAID" {
		t.Fatalf("over-refund err = %v", err)
	}
	// The ledger now has 1 credit payment entry + 2 debit refund entries.
	ledger2, err := svc.ListPaymentsLedger(admin, 100)
	if err != nil {
		t.Fatal(err)
	}
	debits := 0
	for _, e := range ledger2.Ledger {
		if e.EntryType == "refund" && e.Direction == "debit" {
			debits++
		}
	}
	if len(ledger2.Refunds) != 2 || debits != 2 {
		t.Fatalf("after refunds: refunds=%d debit entries=%d", len(ledger2.Refunds), debits)
	}
	// A refund event reached the bus.
	// (Event publication is also asserted separately.)
	// Unknown payment id is 404, and an unknown intent id is 404.
	if _, err := svc.RefundPayment(admin, "pay_missing", 10, ""); !errors.As(err, &ae) || ae.HTTPStatus != 404 {
		t.Fatalf("missing payment refund err = %v", err)
	}
}

// TestPaymentRefundEvents verifies refund emits billing.refund_created with
// actor attribution and that a publish failure aborts the refund.
func TestPaymentRefundEvents(t *testing.T) {
	bus := events.NewMemoryBus()
	var got []recorded
	recordEvents(bus, &got)
	svc := NewService(NewMemoryUsage(), clock.Fixed{T: time.Unix(1_700_000_000, 0)}).WithEventBus(bus)
	admin := ctxFor("a1", "tnt_a", auth.RoleAdmin)
	inv, err := svc.CreateInvoice(admin, time.Unix(1, 0), time.Unix(100000, 0), 100000, 1, 12000)
	if err != nil {
		t.Fatal(err)
	}
	intent, err := svc.CreatePaymentIntent(admin, inv.ID(), "bank_transfer")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ConfirmPayment(admin, intent.ID(), "REF"); err != nil {
		t.Fatal(err)
	}
	pay, err := svc.PaymentForIntent(admin, intent.ID())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range got {
		if ev.name == "billing.payment_confirmed" {
			found = true
			if ev.metadata["actor_type"] != "user" || ev.metadata["actor_id"] != "a1" {
				t.Fatalf("payment_confirmed metadata = %v", ev.metadata)
			}
		}
	}
	if !found {
		t.Fatalf("payment_confirmed event missing: %v", got)
	}
	got = nil
	if _, err := svc.RefundPayment(admin, pay.ID(), 100, "reason"); err != nil {
		t.Fatal(err)
	}
	found = false
	for _, ev := range got {
		if ev.name == "billing.refund_created" {
			found = true
			if ev.metadata["actor_type"] != "user" || ev.metadata["actor_id"] != "a1" {
				t.Fatalf("refund metadata = %v", ev.metadata)
			}
		}
	}
	if !found {
		t.Fatalf("refund_created event missing: %v", got)
	}
}

// TestRefundPublishFailureRollsBack verifies a failed event publication does
// not leave a refund recorded (the next read must not see it).
func TestRefundPublishFailureRollsBack(t *testing.T) {
	bus := events.NewMemoryBus()
	svc := NewService(NewMemoryUsage(), clock.Fixed{T: time.Unix(1_700_000_000, 0)}).WithEventBus(bus)
	admin := ctxFor("a1", "tnt_a", auth.RoleAdmin)
	inv, err := svc.CreateInvoice(admin, time.Unix(1, 0), time.Unix(100000, 0), 100000, 1, 12000)
	if err != nil {
		t.Fatal(err)
	}
	intent, err := svc.CreatePaymentIntent(admin, inv.ID(), "bank_transfer")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ConfirmPayment(admin, intent.ID(), "REF"); err != nil {
		t.Fatal(err)
	}
	pay, _ := svc.PaymentForIntent(admin, intent.ID())
	// Subscribe a failing handler for refund events only.
	bus.Subscribe("billing.refund_created", func(_ context.Context, _ events.Envelope) error {
		return errors.New("bus down")
	})
	if _, err := svc.RefundPayment(admin, pay.ID(), 100, ""); err == nil {
		t.Fatal("refund succeeded although its event failed")
	}
	// In-memory refund must be rolled back (removed) when publication fails.
	ledger, err := svc.ListPaymentsLedger(admin, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger.Refunds) != 0 {
		t.Fatalf("failed refund left %d refund rows", len(ledger.Refunds))
	}
	debit := 0
	for _, e := range ledger.Ledger {
		if e.EntryType == "refund" {
			debit++
		}
	}
	if debit != 0 {
		t.Fatalf("failed refund left %d ledger entries", debit)
	}
	if ctx := context.Background(); ctx == nil {
		t.Fatal("unreachable")
	}
}
