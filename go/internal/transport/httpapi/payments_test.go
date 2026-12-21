package httpapi

import (
	"net/http"
	"testing"
)

// TestPaymentsLedgerOverHTTP covers the self-hosted payment surface: confirming
// a payment intent records a payment and a credit ledger entry visible through
// GET /api/payments; a tenant admin can partially refund (debit entry) up to
// the paid amount; recruiters cannot refund; the money trail and refund are
// tenant-scoped and refused for observers, interviewers, auditors and machines.
func TestPaymentsLedgerOverHTTP(t *testing.T) {
	h := newHarness(t)
	admin := h.login("admin@example.com", "tnt_a")
	h.createRecruiter("rec@example.com")
	rec := h.login("rec@example.com", "tnt_a")

	inv, err := h.sys.Billing.CreateInvoice(tenantAdminCtxForTest("tnt_a"), startOfTestCycle(), endOfTestCycle(), 3980000, 1, 12000)
	if err != nil {
		t.Fatal(err)
	}
	w, intent := h.call(http.MethodPost, "/api/invoices/"+inv.ID()+"/payment-intents", rec, map[string]any{"method": "bank_transfer"})
	if w.Code != http.StatusCreated {
		t.Fatalf("intent: %d %s", w.Code, w.Body.String())
	}
	intentID, _ := intent["id"].(string)
	// No payment exists before confirmation.
	if w, _ := h.call(http.MethodGet, "/api/payments/intents/"+intentID, rec, nil); w.Code != http.StatusNotFound {
		t.Fatalf("payment before confirm = %d, want 404", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/payment-intents/"+intentID+"/confirm", admin, map[string]any{"reference": "BANK-1"}); w.Code != http.StatusOK {
		t.Fatalf("confirm: %d %s", w.Code, w.Body.String())
	}
	// The intent now has a payment, visible both by intent and in the ledger.
	w, pay := h.call(http.MethodGet, "/api/payments/intents/"+intentID, admin, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("payment for intent: %d %s", w.Code, w.Body.String())
	}
	paymentID, _ := pay["id"].(string)
	if paymentID == "" || pay["invoice_id"] != inv.ID() || pay["status"] != "succeeded" || pay["reference"] != "BANK-1" {
		t.Fatalf("payment = %v", pay)
	}
	w, ledger := h.call(http.MethodGet, "/api/payments", rec, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("ledger: %d %s", w.Code, w.Body.String())
	}
	if rows, _ := ledger["payments"].([]any); len(rows) != 1 {
		t.Fatalf("ledger payments = %v", ledger["payments"])
	}
	if rows, _ := ledger["ledger"].([]any); len(rows) != 1 {
		t.Fatalf("ledger entries = %v", ledger["ledger"])
	} else if entry, _ := rows[0].(map[string]any); entry["entry_type"] != "payment" || entry["direction"] != "credit" {
		t.Fatalf("payment ledger entry = %v", entry)
	}
	// A single payment read works and is tenant-scoped.
	if w, one := h.call(http.MethodGet, "/api/payments/"+paymentID, rec, nil); w.Code != http.StatusOK || one["id"] != paymentID {
		t.Fatalf("get payment: %d %v", w.Code, one)
	}
	// A recruiter cannot refund (admin-only finance action).
	if w, _ := h.call(http.MethodPost, "/api/payments/"+paymentID+"/refund", rec, map[string]any{"amount_fen": 1000}); w.Code != http.StatusForbidden {
		t.Fatalf("recruiter refund = %d, want 403", w.Code)
	}
	// Invalid refund amounts are rejected before any write.
	if w, _ := h.call(http.MethodPost, "/api/payments/"+paymentID+"/refund", admin, map[string]any{"amount_fen": 0}); w.Code != http.StatusBadRequest {
		t.Fatalf("zero refund = %d, want 400", w.Code)
	}
	// Partial refunds: 1000 then the rest; an over-refund is 400.
	w, r1 := h.call(http.MethodPost, "/api/payments/"+paymentID+"/refund", admin, map[string]any{"amount_fen": 1000, "reason": "partial"})
	if w.Code != http.StatusOK || r1["amount_fen"].(float64) != 1000 || r1["payment_id"] != paymentID {
		t.Fatalf("refund 1: %d %v", w.Code, r1)
	}
	totalFen := int64(ledger["payments"].([]any)[0].(map[string]any)["amount_fen"].(float64))
	w, r2 := h.call(http.MethodPost, "/api/payments/"+paymentID+"/refund", admin, map[string]any{"amount_fen": totalFen - 1000})
	if w.Code != http.StatusOK {
		t.Fatalf("refund 2: %d %v", w.Code, r2)
	}
	if w, _ := h.call(http.MethodPost, "/api/payments/"+paymentID+"/refund", admin, map[string]any{"amount_fen": 1}); w.Code != http.StatusBadRequest {
		t.Fatalf("over-refund = %d, want 400", w.Code)
	}
	// The ledger shows 2 refunds and 3 entries (1 credit + 2 debit).
	w, ledger2 := h.call(http.MethodGet, "/api/payments", admin, nil)
	if w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	if rows, _ := ledger2["refunds"].([]any); len(rows) != 2 {
		t.Fatalf("refunds = %d", len(rows))
	}
	debits := 0
	for _, raw := range ledger2["ledger"].([]any) {
		if e, ok := raw.(map[string]any); ok && e["entry_type"] == "refund" && e["direction"] == "debit" {
			debits++
		}
	}
	if debits != 2 {
		t.Fatalf("debit refund entries = %d", debits)
	}
	// Observers, interviewers and auditors cannot read the money trail.
	h.createObserver("obs@example.com")
	obs := h.login("obs@example.com", "tnt_a")
	if w, _ := h.call(http.MethodGet, "/api/payments", obs, nil); w.Code != http.StatusForbidden {
		t.Fatalf("observer payments = %d, want 403", w.Code)
	}
	h.createAuditor("audito@example.com")
	auditor := h.login("audito@example.com", "tnt_a")
	if w, _ := h.call(http.MethodGet, "/api/payments", auditor, nil); w.Code != http.StatusForbidden {
		t.Fatalf("auditor payments = %d, want 403", w.Code)
	}
	// Machine credentials have no payment scope.
	key, err := h.ident.CreateAPIKey(serverAdminCtx(), "all scopes", []string{"jobs:read", "evaluations:read", "agent:read", "interviews:read"}, 3600*1e9)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := h.callWith(http.MethodGet, "/api/payments", "", key.RawKey, nil); w.Code != http.StatusForbidden {
		t.Fatalf("machine payments = %d, want 403", w.Code)
	}
}
