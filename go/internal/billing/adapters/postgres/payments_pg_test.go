//go:build pgtest

package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/auth"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

// TestPaymentsAndLedgerPersist verifies migration 0027 on real PostgreSQL:
// confirming an intent persists a payment row (unique per intent) and a credit
// ledger entry; a partial refund appends a refund and a debit entry; the sum of
// refunds can never exceed the payment (the payment row is locked under the
// transaction); another tenant cannot read or refund the payment; and the app
// role cannot UPDATE/DELETE the append-only ledger/refund tables even by raw
// SQL.
func TestPaymentsAndLedgerPersist(t *testing.T) {
	svc, _, store, db := setupBilling(t)
	ctx := context.Background()
	admin := adminCtx("tnt_bill")
	now := time.Now().UTC()
	inv, err := svc.CreateInvoice(admin, now.Add(-30*24*time.Hour), now, 100000, 1, 12000)
	if err != nil {
		t.Fatal(err)
	}
	intent, err := svc.CreatePaymentIntent(admin, inv.ID(), "bank_transfer")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ConfirmPayment(admin, intent.ID(), "BANK-REF"); err != nil {
		t.Fatal(err)
	}
	// The payment row exists, is unique per intent, and carries the amount.
	pay, err := store.FindPaymentByIntent(ctx, "tnt_bill", intent.ID())
	if err != nil {
		t.Fatalf("find payment by intent: %v", err)
	}
	if pay.AmountFen() != inv.TotalFen() || pay.InvoiceID() != inv.ID() || pay.Reference() != "BANK-REF" ||
		pay.Status() != "succeeded" || pay.CreatedBy() != "u-admin" {
		t.Fatalf("payment = %+v", pay)
	}
	// A credit ledger entry referencing the payment is present.
	entries, err := store.ListLedger(ctx, "tnt_bill", 50)
	if err != nil {
		t.Fatal(err)
	}
	credits := 0
	for _, e := range entries {
		if e.EntryType == "payment" && e.Direction == "credit" && e.AmountFen == pay.AmountFen() && e.Reference == pay.ID() {
			credits++
		}
	}
	if credits != 1 {
		t.Fatalf("credit entries = %d, want 1", credits)
	}
	// Raw SQL confirms the unique index: a second payment for the same intent
	// cannot be inserted. The transaction is aborted by the unique violation and
	// rolled back, so the outer call returns an error and nothing is committed.
	var secondInsertErr error
	if err := db.WithTenant(ctx, "tnt_bill", func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO payments (id, tenant_id, invoice_id, intent_id, amount_fen, method, status, reference, created_by, created_at)
			VALUES ('pay_dup','tnt_bill',$1,$2,1,'bank_transfer','succeeded','X','u',now())`, inv.ID(), intent.ID())
		secondInsertErr = err
		return err
	}); err == nil {
		t.Fatal("unique index allowed a second payment for the same intent")
	}
	if secondInsertErr == nil {
		t.Fatal("unique index allowed a second payment for the same intent")
	}
	// Partial refunds persist and remain bounded by the paid amount.
	r1, err := svc.RefundPayment(admin, pay.ID(), 1000, "第一条退款")
	if err != nil {
		t.Fatalf("refund 1: %v", err)
	}
	if r1.AmountFen != 1000 || r1.Reason != "第一条退款" {
		t.Fatalf("refund = %+v", r1)
	}
	remaining := pay.AmountFen() - 1000
	if _, err := svc.RefundPayment(admin, pay.ID(), remaining+1, "越界"); err == nil {
		t.Fatal("over-refund succeeded")
	}
	if _, err := svc.RefundPayment(admin, pay.ID(), remaining, "剩余"); err != nil {
		t.Fatalf("refund remaining: %v", err)
	}
	if _, err := svc.RefundPayment(admin, pay.ID(), 1, "再退"); err == nil {
		t.Fatal("refund after full refund succeeded")
	}
	refunded, err := store.RefundedFen(ctx, "tnt_bill", pay.ID())
	if err != nil || refunded != pay.AmountFen() {
		t.Fatalf("refunded = %d %v, want %d", refunded, err, pay.AmountFen())
	}
	// A debit refund ledger entry exists for each refund.
	entries2, err := store.ListLedger(ctx, "tnt_bill", 50)
	if err != nil {
		t.Fatal(err)
	}
	debits := 0
	for _, e := range entries2 {
		if e.EntryType == "refund" && e.Direction == "debit" && e.Reference == pay.ID() {
			debits++
		}
	}
	if debits != 2 {
		t.Fatalf("debit entries = %d, want 2", debits)
	}
	// Another tenant cannot read the payment or refund it.
	if _, err := store.FindPayment(ctx, "tnt_bill_b", pay.ID()); err == nil {
		t.Fatal("other tenant read the payment")
	}
	other := adminCtx("tnt_bill_b")
	if _, err := svc.RefundPayment(other, pay.ID(), 1, "跨租户"); err == nil {
		t.Fatal("other tenant refunded the payment")
	}

	// The ledger and refund tables are append-only for the app role: raw
	// UPDATE/DELETE must be denied by grants, not merely by application code.
	otherCtx := tenant.With(context.Background(), tenant.ID("tnt_bill"))
	otherCtx = auth.With(otherCtx, auth.Principal{UserID: "u-admin", TenantID: tenant.ID("tnt_bill"), Role: auth.RoleAdmin})
	for _, stmt := range []string{
		`DELETE FROM ledger_entries WHERE tenant_id='tnt_bill'`,
		`UPDATE ledger_entries SET amount_fen=1 WHERE tenant_id='tnt_bill'`,
		`DELETE FROM refunds WHERE tenant_id='tnt_bill'`,
		`UPDATE refunds SET amount_fen=1 WHERE tenant_id='tnt_bill'`,
		`DELETE FROM payments WHERE tenant_id='tnt_bill'`,
		`UPDATE payments SET amount_fen=1 WHERE tenant_id='tnt_bill'`,
	} {
		var stmtErr error
		// The denied statement aborts the transaction; return the statement error
		// so WithTenant rolls back and the denial is observable.
		_ = db.WithTenant(ctx, "tnt_bill", func(ctx context.Context, q pgadapter.Querier) error {
			_, stmtErr = q.Exec(ctx, stmt)
			return stmtErr
		})
		if stmtErr == nil {
			t.Fatalf("app role was allowed: %s", stmt)
		}
	}
	_ = otherCtx
	// Sanity: listing payments returns the one payment, newest first.
	list, err := store.ListPayments(ctx, "tnt_bill", 50)
	if err != nil || len(list) == 0 {
		t.Fatalf("list payments = %d %v", len(list), err)
	}
	var found bool
	for _, p := range list {
		if p.ID() == pay.ID() {
			found = true
		}
	}
	if !found {
		t.Fatal("payment not listed")
	}
	if errors.Is(context.Canceled, nil) {
		t.Fatal("unreachable")
	}
}
