package domain

import (
	"errors"
	"testing"
	"time"
)

func TestNewPaymentValidation(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	// Valid payment: defaults method, status succeeded.
	p, err := NewPayment("tnt_a", "inv_1", "payint_1", "", 1000, "REF-1", "u1", now)
	if err != nil {
		t.Fatalf("valid: %v", err)
	}
	if p.Status() != PaymentSucceeded || p.Method() != "bank_transfer" || p.AmountFen() != 1000 ||
		p.ID() == "" || p.Reference() != "REF-1" || p.CreatedBy() != "u1" {
		t.Fatalf("payment = %+v", p)
	}
	// Invalid inputs.
	cases := []struct {
		name                                       string
		tenant, invoice, intent, method, reference string
		amount                                     int64
	}{
		{"missing tenant", "", "inv", "int", "", "REF", 100},
		{"missing invoice", "t", "", "int", "", "REF", 100},
		{"missing intent", "t", "inv", "", "", "REF", 100},
		{"zero amount", "t", "inv", "int", "", "REF", 0},
		{"negative amount", "t", "inv", "int", "", "REF", -5},
		{"missing reference", "t", "inv", "int", "", "", 100},
		{"over-long reference", "t", "inv", "int", "", string(make([]byte, 201)), 100},
	}
	for _, c := range cases {
		if _, err := NewPayment(c.tenant, c.invoice, c.intent, c.method, c.amount, c.reference, "u", now); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s: err = %v, want ErrInvalidInput", c.name, err)
		}
	}
}

func TestRefundByValidationAndGetters(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r, err := NewRefundBy("tnt_a", "pay_1", 500, 1000, "partial", "u1", now)
	if err != nil {
		t.Fatalf("valid: %v", err)
	}
	if r.ID() == "" || r.TenantID() != "tnt_a" || r.PaymentID() != "pay_1" || r.AmountFen() != 500 ||
		r.Reason() != "partial" || r.CreatedBy() != "u1" || !r.CreatedAt().Equal(now) {
		t.Fatalf("refund = %+v", r)
	}
	if len(r.Events()) != 1 || r.Events()[0].Name != "billing.refund_created" {
		t.Fatalf("events = %+v", r.Events())
	}
	// The remaining refundable amount bounds the refund; zero/negative rejected.
	if _, err := NewRefundBy("tnt_a", "pay_1", 501, 500, "", "u1", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("over remaining err = %v", err)
	}
	if _, err := NewRefundBy("tnt_a", "pay_1", 0, 500, "", "u1", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("zero err = %v", err)
	}
	// NewRefund keeps the old signature and records no creator.
	old, err := NewRefund("tnt_a", "pay_1", 100, 1000, "", now)
	if err != nil || old.CreatedBy() != "" {
		t.Fatalf("old refund = %+v %v", old, err)
	}
	// Rehydrate emits no events and preserves fields.
	restored := RehydrateRefund("refund_9", "tnt_a", "pay_1", 300, "r", "u2", now)
	if len(restored.Events()) != 0 || restored.AmountFen() != 300 || restored.CreatedBy() != "u2" {
		t.Fatalf("restored = %+v", restored)
	}
}

func TestNewLedgerEntryValidation(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	e, err := NewLedgerEntry("tnt_a", "payment", "credit", 1000, "ref", nil, now)
	if err != nil {
		t.Fatalf("valid: %v", err)
	}
	if e.ID == "" || e.Metadata == nil || e.AmountFen != 1000 || e.EntryType != "payment" || e.Direction != "credit" {
		t.Fatalf("entry = %+v", e)
	}
	for _, c := range []struct {
		name             string
		tenant, typ, dir string
		amount           int64
	}{
		{"missing tenant", "", "payment", "credit", 100},
		{"zero amount", "t", "payment", "credit", 0},
		{"unknown type", "t", "gift", "credit", 100},
		{"unknown direction", "t", "payment", "sideways", 100},
	} {
		if _, err := NewLedgerEntry(c.tenant, c.typ, c.dir, c.amount, "", nil, now); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s: err = %v", c.name, err)
		}
	}
	// Rehydrated fields survive.
	p := RehydratePayment("pay_1", "tnt_a", "inv_1", "payint_1", "bank_transfer", PaymentSucceeded, "REF", "u1", 1000, now)
	if p.ID() != "pay_1" || p.InvoiceID() != "inv_1" || p.IntentID() != "payint_1" || p.AmountFen() != 1000 ||
		p.Reference() != "REF" || p.CreatedBy() != "u1" {
		t.Fatalf("payment rehydrate = %+v", p)
	}
}
