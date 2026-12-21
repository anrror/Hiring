package httpapi

import (
	"net/http"
	"testing"
)

// TestBillingOverHTTP verifies the tenant billing read model and the payment
// flow: a recruiter may read /api/billing, open a payment intent for an open
// invoice and list intents; only an admin may confirm; observers, interviewers
// and auditors may not read billing at all.
func TestBillingOverHTTP(t *testing.T) {
	h := newHarness(t)
	admin := h.login("admin@example.com", "tnt_a")
	h.createRecruiter("rec@example.com")
	rec := h.login("rec@example.com", "tnt_a")

	// The admin creates an invoice directly through the application (billing
	// invoice creation is a commercial action; there is no tenant HTTP route
	// for it, by design).
	inv, err := h.sys.Billing.CreateInvoice(tenantAdminCtxForTest("tnt_a"), startOfTestCycle(), endOfTestCycle(), 3980000, 1, 12000)
	if err != nil {
		t.Fatal(err)
	}
	// Tenant billing summary: recruiter and admin may read.
	for _, token := range []string{admin, rec} {
		w, summary := h.call(http.MethodGet, "/api/billing", token, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("billing summary: %d %s", w.Code, w.Body.String())
		}
		if summary["tenant_id"] != "tnt_a" {
			t.Fatalf("summary tenant = %v", summary["tenant_id"])
		}
		invoices, _ := summary["invoices"].([]any)
		if len(invoices) != 1 {
			t.Fatalf("summary invoices = %d", len(invoices))
		}
	}
	// Invoice detail is tenant scoped.
	if w, detail := h.call(http.MethodGet, "/api/invoices/"+inv.ID(), rec, nil); w.Code != http.StatusOK {
		t.Fatalf("invoice detail = %d %s", w.Code, w.Body.String())
	} else if detail["id"] != inv.ID() || detail["total_fen"].(float64) <= 0 {
		t.Fatalf("invoice detail = %v", detail)
	}
	if w, _ := h.call(http.MethodGet, "/api/invoices/inv_missing", rec, nil); w.Code != http.StatusNotFound {
		t.Fatalf("missing invoice = %d, want 404", w.Code)
	}
	// A recruiter may open a payment intent and list intents.
	w, intent := h.call(http.MethodPost, "/api/invoices/"+inv.ID()+"/payment-intents", rec, map[string]any{"method": "bank_transfer"})
	if w.Code != http.StatusCreated {
		t.Fatalf("payment intent = %d %s", w.Code, w.Body.String())
	}
	intentID, _ := intent["id"].(string)
	if intentID == "" || intent["amount_fen"].(float64) != detailFen(t, h, inv.ID(), rec) {
		t.Fatalf("intent = %v", intent)
	}
	w, list := h.call(http.MethodGet, "/api/payment-intents", rec, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list intents = %d", w.Code)
	}
	if rows, _ := list["payment_intents"].([]any); len(rows) != 1 {
		t.Fatalf("intents = %v", list["payment_intents"])
	}
	// A recruiter may not confirm payment (admin-only ledger action).
	if w, _ := h.call(http.MethodPost, "/api/payment-intents/"+intentID+"/confirm", rec, map[string]any{"reference": "REF"}); w.Code != http.StatusForbidden {
		t.Fatalf("recruiter confirm = %d, want 403", w.Code)
	}
	// Admin confirms; the invoice is paid.
	if w, _ := h.call(http.MethodPost, "/api/payment-intents/"+intentID+"/confirm", admin, map[string]any{"reference": "REF-1"}); w.Code != http.StatusOK {
		t.Fatalf("admin confirm = %d %s", w.Code, w.Body.String())
	}
	w, detail2 := h.call(http.MethodGet, "/api/invoices/"+inv.ID(), admin, nil)
	if w.Code != http.StatusOK || detail2["status"] != "paid" || detail2["payment_ref"] != "REF-1" {
		t.Fatalf("paid invoice = %d %v", w.Code, detail2)
	}
	// A second intent on a paid invoice is refused.
	if w, _ := h.call(http.MethodPost, "/api/invoices/"+inv.ID()+"/payment-intents", admin, map[string]any{"method": "bank_transfer"}); w.Code != http.StatusConflict {
		t.Fatalf("intent on paid invoice = %d, want 409", w.Code)
	}
	// Auditor, interviewer and observer cannot read billing.
	h.createAuditor("audito@example.com")
	auditor := h.login("audito@example.com", "tnt_a")
	if w, _ := h.call(http.MethodGet, "/api/billing", auditor, nil); w.Code != http.StatusForbidden {
		t.Fatalf("auditor billing = %d, want 403", w.Code)
	}
	h.createInterviewer("iv@example.com")
	iv := h.login("iv@example.com", "tnt_a")
	if w, _ := h.call(http.MethodGet, "/api/billing", iv, nil); w.Code != http.StatusForbidden {
		t.Fatalf("interviewer billing = %d, want 403", w.Code)
	}
	h.createObserver("obs@example.com")
	obs := h.login("obs@example.com", "tnt_a")
	if w, _ := h.call(http.MethodGet, "/api/billing", obs, nil); w.Code != http.StatusForbidden {
		t.Fatalf("observer billing = %d, want 403", w.Code)
	}
	// Machine credentials cannot reach billing (no machine scope).
	key, err := h.ident.CreateAPIKey(serverAdminCtx(), "all scopes", []string{"jobs:read", "evaluations:read", "agent:read", "interviews:read"}, 3600*1e9)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := h.callWith(http.MethodGet, "/api/billing", "", key.RawKey, nil); w.Code != http.StatusForbidden {
		t.Fatalf("machine billing = %d, want 403", w.Code)
	}
	if w, _ := h.callWith(http.MethodGet, "/api/invoices/"+inv.ID(), "", key.RawKey, nil); w.Code != http.StatusForbidden {
		t.Fatalf("machine invoice = %d, want 403", w.Code)
	}
}

func detailFen(t *testing.T, h *harness, invoiceID, token string) float64 {
	t.Helper()
	w, d := h.call(http.MethodGet, "/api/invoices/"+invoiceID, token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("invoice detail = %d", w.Code)
	}
	total, _ := d["total_fen"].(float64)
	return total
}

// TestPlatformBillingOverHTTP verifies the control-plane commercial routes:
// plans list, tenant billing summary, subscription assignment/cancel, current
// invoice generation (idempotent) and marking paid. All require a platform
// session; a tenant admin session is rejected by the platform cookie check.
func TestPlatformBillingOverHTTP(t *testing.T) {
	h, pid := platformHarness(t)
	// A tenant is created through the control plane.
	w, tenant := h.platformCall(http.MethodPost, "/api/platform/tenants", pid, map[string]any{
		"slug": "billing-corp", "name": "Billing", "region": "cn-east",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create tenant: %d %v", w.Code, tenant)
	}
	tnID := tenant["id"].(string)
	// Plans catalog is platform admin only.
	if w, _ := h.platformCall(http.MethodGet, "/api/platform/plans", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("plans without session = %d, want 401", w.Code)
	}
	w, plans := h.platformCall(http.MethodGet, "/api/platform/plans", pid, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("plans = %d %s", w.Code, w.Body.String())
	}
	if rows, _ := plans["plans"].([]any); len(rows) != 7 {
		t.Fatalf("plans = %d, want 7", len(rows))
	}
	// Subscription assignment requires a catalog plan.
	if w, _ := h.platformCall(http.MethodPost, "/api/platform/tenants/"+tnID+"/subscription", pid, map[string]any{"plan_id": "plan_nope"}); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown plan = %d, want 400", w.Code)
	}
	w, sub := h.platformCall(http.MethodPost, "/api/platform/tenants/"+tnID+"/subscription", pid, map[string]any{"plan_id": "plan-ai-business", "cycle": "annual"})
	if w.Code != http.StatusCreated {
		t.Fatalf("subscription = %d %s", w.Code, w.Body.String())
	}
	if sub["plan_id"] != "plan-ai-business" || sub["status"] != "active" {
		t.Fatalf("subscription = %v", sub)
	}
	if w, _ := h.platformCall(http.MethodPost, "/api/platform/tenants/"+tnID+"/subscription", pid, map[string]any{"plan_id": "plan-ai-team"}); w.Code != http.StatusConflict {
		t.Fatalf("second subscription = %d, want 409", w.Code)
	}
	// Tenant billing summary shows the plan and included hours.
	w, billing := h.platformCall(http.MethodGet, "/api/platform/tenants/"+tnID+"/billing", pid, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("tenant billing = %d %s", w.Code, w.Body.String())
	}
	plan, _ := billing["plan"].(map[string]any)
	if plan == nil || plan["id"] != "plan-ai-business" || billing["included_ai_hours"].(float64) != 1000 {
		t.Fatalf("tenant billing = %v", billing)
	}
	// Generate the current-period invoice; a second call returns the same one.
	w, inv := h.platformCall(http.MethodPost, "/api/platform/tenants/"+tnID+"/invoice", pid, map[string]any{})
	if w.Code != http.StatusCreated {
		t.Fatalf("invoice = %d %s", w.Code, w.Body.String())
	}
	invID := inv["id"].(string)
	if inv["total_fen"].(float64) <= 0 {
		t.Fatalf("invoice = %v", inv)
	}
	w, inv2 := h.platformCall(http.MethodPost, "/api/platform/tenants/"+tnID+"/invoice", pid, map[string]any{})
	if w.Code != http.StatusCreated || inv2["id"] != invID {
		t.Fatalf("invoice idempotency = %d %v", w.Code, inv2)
	}
	// List and detail require the tenant parameter.
	if w, _ := h.platformCall(http.MethodGet, "/api/platform/invoices", pid, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("invoice list without tenant = %d, want 400", w.Code)
	}
	w, list := h.platformCall(http.MethodGet, "/api/platform/invoices?tenant="+tnID, pid, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("invoice list = %d", w.Code)
	}
	if rows, _ := list["invoices"].([]any); len(rows) != 1 {
		t.Fatalf("invoices = %d", len(rows))
	}
	if w, d := h.platformCall(http.MethodGet, "/api/platform/invoices/"+invID+"?tenant="+tnID, pid, nil); w.Code != http.StatusOK || d["id"] != invID {
		t.Fatalf("invoice detail = %d %v", w.Code, d)
	}
	// Mark paid, then a second mark conflicts.
	if w, paid := h.platformCall(http.MethodPost, "/api/platform/invoices/"+invID+"/pay?tenant="+tnID, pid, map[string]any{"payment_ref": "BANK-9"}); w.Code != http.StatusOK || paid["status"] != "paid" {
		t.Fatalf("pay = %d %v", w.Code, paid)
	}
	if w, _ := h.platformCall(http.MethodPost, "/api/platform/invoices/"+invID+"/pay?tenant="+tnID, pid, map[string]any{"payment_ref": "BANK-9"}); w.Code != http.StatusConflict {
		t.Fatalf("double pay = %d, want 409", w.Code)
	}
	// Cancel subscription, then a new assignment succeeds.
	if w, _ := h.platformCall(http.MethodPost, "/api/platform/tenants/"+tnID+"/subscription/cancel", pid, map[string]any{"subscription_id": sub["id"]}); w.Code != http.StatusOK {
		t.Fatalf("cancel subscription = %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.platformCall(http.MethodPost, "/api/platform/tenants/"+tnID+"/subscription", pid, map[string]any{"plan_id": "plan-ai-team", "cycle": "monthly"}); w.Code != http.StatusCreated {
		t.Fatalf("assign after cancel = %d %s", w.Code, w.Body.String())
	}
	// A tenant cookie cannot use the platform billing routes.
	admin := h.login("admin@example.com", "tnt_a")
	if w, _ := h.platformCall(http.MethodGet, "/api/platform/plans", admin, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("tenant admin plans = %d, want 401", w.Code)
	}
	// Unknown tenant billing is 404.
	if w, _ := h.platformCall(http.MethodGet, "/api/platform/tenants/tnt_missing/billing", pid, nil); w.Code != http.StatusNotFound {
		t.Fatalf("missing tenant billing = %d, want 404", w.Code)
	}
}
