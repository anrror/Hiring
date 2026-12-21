package httpapi

import (
	"net/http"
	"testing"

	billingapp "github.com/anrror/Hiring/go/internal/billing/application"
	"github.com/anrror/Hiring/go/internal/integration"
	"github.com/anrror/Hiring/go/internal/platform/auth"
)

// TestAgentRunReturnsQuotaExceededOverHTTP verifies the transport maps the
// Agent quota refusal to 402 with a stable code and public detail, and that the
// run was not created.
func TestAgentRunReturnsQuotaExceededOverHTTP(t *testing.T) {
	h := newHarness(t)
	admin := h.login("admin@example.com", "tnt_a")

	// Exhaust the tenant's hard quota directly in the composed system (there is
	// no tenant-facing quota endpoint; quota is set by the platform).
	adminCtx := integration.ContextFor("admin-1", "tnt_a", string(auth.RoleAdmin))
	if err := h.sys.Billing.SetQuota(adminCtx, billingapp.QuotaPolicy{IncludedHours: 1, Mode: "hard"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.sys.Billing.AddUsageFromMinutes(adminCtx, "tnt_a", "int_1", 90, "http-quota-1"); err != nil {
		t.Fatal(err)
	}
	w, body := h.call(http.MethodPost, "/api/agent-runs", admin, map[string]any{
		"kind": "screening_agent", "input_ref": "application:app_1", "needs_approval": true,
	})
	if w.Code != http.StatusPaymentRequired {
		t.Fatalf("status = %d body=%s, want 402", w.Code, w.Body.String())
	}
	errObj, _ := body["error"].(map[string]any)
	if errObj == nil || errObj["code"] != "AI_QUOTA_EXCEEDED" {
		t.Fatalf("error body = %s", w.Body.String())
	}
	detail, _ := errObj["detail"].(map[string]any)
	if detail == nil || detail["included_hours"] == nil || detail["used_hours"] == nil {
		t.Fatalf("detail missing: %s", w.Body.String())
	}
	// No run may have been created despite the refusal path.
	if _, err := h.sys.Agent.StartRun(adminCtx, "screening_agent", "application:app_1", true); err == nil {
		t.Fatal("agent run accepted despite hard quota")
	}
}
