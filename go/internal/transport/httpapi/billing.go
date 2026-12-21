package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	billingapp "github.com/anrror/Hiring/go/internal/billing/application"
	billingdomain "github.com/anrror/Hiring/go/internal/billing/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
)

// ---- billing (tenant view) ----
//
// A tenant admin or recruiter may read the tenant's own billing state and open
// payment intents for its invoices. Commercial state (the plan catalog,
// subscription assignment, invoice generation, marking an invoice paid) is
// platform-admin only: the Node product keeps those behind is_platform_admin,
// and the Go application enforces the same split in the Billing service. No
// machine scope reaches any billing route (fail closed in scope.go).

func planPayload(p billingdomain.Plan) map[string]any {
	features := p.Features
	if features == nil {
		features = []string{}
	}
	return map[string]any{
		"id": p.ID, "code": p.Code, "name": p.Name, "price_fen": p.PriceFen, "seats": p.Seats,
		"ai_hours": p.AIHours, "active_jobs": p.ActiveJobs, "channels": p.Channels, "features": features,
	}
}

func (s *Server) handleBilling(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	summary, err := s.sys.Billing.BillingSummary(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	resp := map[string]any{
		"tenant_id": summary.TenantID, "period_start": summary.PeriodStart, "period_end": summary.PeriodEnd,
		"used_ai_hours": summary.UsedAIHours, "included_ai_hours": summary.IncludedAIHours,
		"invoices": summary.Invoices,
	}
	if summary.Subscription != nil {
		resp["subscription"] = summary.Subscription
	}
	if summary.Plan != nil {
		resp["plan"] = planPayload(*summary.Plan)
	}
	if summary.Quota != nil {
		resp["quota"] = summary.Quota
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleInvoices(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/invoices/")
	parts := strings.Split(rest, "/")
	if len(parts) == 1 && parts[0] != "" && r.Method == http.MethodGet {
		inv, err := s.sys.Billing.GetInvoice(r.Context(), parts[0])
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, inv)
		return
	}
	if len(parts) == 2 && parts[1] == "payment-intents" && r.Method == http.MethodPost {
		var body struct {
			Method string `json:"method"`
		}
		// The body is optional (default method bank_transfer), but an empty body
		// is still a valid request.
		if r.ContentLength != 0 {
			if err := decode(r, &body); err != nil {
				writeError(w, apperr.Invalid("invalid json"))
				return
			}
		}
		intent, err := s.sys.Billing.CreatePaymentIntent(r.Context(), parts[0], strings.TrimSpace(body.Method))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, paymentIntentPayload(intent))
		return
	}
	writeError(w, apperr.NotFound("route not found"))
}

func paymentIntentPayload(p *billingdomain.PaymentIntent) map[string]any {
	return map[string]any{
		"id": p.ID(), "invoice_id": p.InvoiceID(), "amount_fen": p.AmountFen(), "status": p.Status(),
		"method": p.Method(), "reference": p.Reference(), "created_at": p.CreatedAt(), "confirmed_at": p.ConfirmedAt(),
	}
}

func (s *Server) handlePaymentIntents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	rows, err := s.sys.Billing.ListPaymentIntents(r.Context(), 50)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"payment_intents": rows})
}

func (s *Server) handlePaymentIntentAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/payment-intents/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || parts[1] != "confirm" || r.Method != http.MethodPost {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	var body struct {
		Reference string `json:"reference"`
	}
	if err := decode(r, &body); err != nil {
		writeError(w, apperr.Invalid("invalid json"))
		return
	}
	if err := s.sys.Billing.ConfirmPayment(r.Context(), parts[0], strings.TrimSpace(body.Reference)); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- platform commercial management ----

func (s *Server) handlePlatformPlans(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	plans, err := s.sys.Billing.PlatformListPlans(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(plans))
	for _, p := range plans {
		out = append(out, planPayload(p))
	}
	writeJSON(w, http.StatusOK, map[string]any{"plans": out})
}

func (s *Server) handlePlatformInvoices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	tenantID := strings.TrimSpace(r.URL.Query().Get("tenant"))
	if tenantID == "" {
		// Listing every tenant's invoices would need a cross-tenant read path.
		// The control plane works one verified tenant at a time (same rule as
		// the usage endpoint): the tenant id is required.
		writeError(w, apperr.Invalid("tenant is required"))
		return
	}
	if _, err := s.sys.Tenants.Get(r.Context(), tenantID); err != nil {
		writeError(w, err)
		return
	}
	limit := 20
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}
	rows, err := s.sys.Billing.PlatformListInvoices(r.Context(), tenantID, limit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invoices": rows})
}

// handlePlatformInvoiceAction handles GET /api/platform/invoices/{id}?tenant=...
// and POST /api/platform/invoices/{id}/pay?tenant=... . The tenant comes from the
// query and is verified through the Tenant context; the invoice read still runs
// under that tenant's RLS scope.
func (s *Server) handlePlatformInvoiceAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/platform/invoices/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	invoiceID := parts[0]
	tenantID := strings.TrimSpace(r.URL.Query().Get("tenant"))
	if tenantID == "" {
		writeError(w, apperr.Invalid("tenant is required"))
		return
	}
	if _, err := s.sys.Tenants.Get(r.Context(), tenantID); err != nil {
		writeError(w, err)
		return
	}
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		inv, err := s.sys.Billing.PlatformGetInvoice(r.Context(), tenantID, invoiceID)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, inv)
	case len(parts) == 2 && parts[1] == "pay" && r.Method == http.MethodPost:
		var body struct {
			PaymentRef string `json:"payment_ref"`
		}
		if r.ContentLength != 0 {
			if err := decode(r, &body); err != nil {
				writeError(w, apperr.Invalid("invalid json"))
				return
			}
		}
		inv, err := s.sys.Billing.PlatformMarkInvoicePaid(r.Context(), tenantID, invoiceID, body.PaymentRef)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, inv)
	default:
		writeError(w, apperr.NotFound("route not found"))
	}
}

// handlePlatformTenantCommercial handles the tenant-scoped commercial actions
// that are not part of the tenant lifecycle: subscription assignment/cancel,
// billing summary, current-cycle invoice generation and listing invoices.
func (s *Server) handlePlatformTenantCommercial(w http.ResponseWriter, r *http.Request, tenantID, action string) bool {
	switch action {
	case "billing":
		if r.Method != http.MethodGet {
			writeError(w, apperr.Invalid("method not allowed"))
			return true
		}
		view, err := s.sys.Billing.PlatformTenantBilling(r.Context(), tenantID, time.Now())
		if err != nil {
			writeError(w, err)
			return true
		}
		resp := map[string]any{
			"tenant_id": view.TenantID, "period_start": view.PeriodStart, "period_end": view.PeriodEnd,
			"used_ai_hours": view.UsedAIHours, "included_ai_hours": view.IncludedAIHours, "invoices": view.Invoices,
		}
		if view.Subscription != nil {
			resp["subscription"] = view.Subscription
		}
		if view.Plan != nil {
			resp["plan"] = planPayload(*view.Plan)
		}
		if view.Quota != nil {
			resp["quota"] = view.Quota
		}
		writeJSON(w, http.StatusOK, resp)
		return true
	case "subscription":
		if r.Method != http.MethodPost {
			writeError(w, apperr.Invalid("method not allowed"))
			return true
		}
		var body struct {
			PlanID string `json:"plan_id"`
			Cycle  string `json:"cycle"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return true
		}
		if strings.TrimSpace(body.Cycle) == "" {
			body.Cycle = "annual"
		}
		sub, err := s.sys.Billing.PlatformAssignSubscription(r.Context(), tenantID, body.PlanID, body.Cycle)
		if err != nil {
			writeError(w, err)
			return true
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"id": sub.ID(), "plan_id": sub.PlanID(), "cycle": sub.Cycle(), "status": sub.Status(), "started_at": sub.StartedAt(),
		})
		return true
	case "subscription/cancel":
		if r.Method != http.MethodPost {
			writeError(w, apperr.Invalid("method not allowed"))
			return true
		}
		var body struct {
			SubscriptionID string `json:"subscription_id"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return true
		}
		if err := s.sys.Billing.PlatformCancelSubscription(r.Context(), tenantID, body.SubscriptionID); err != nil {
			writeError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return true
	case "invoice":
		if r.Method != http.MethodPost {
			writeError(w, apperr.Invalid("method not allowed"))
			return true
		}
		start, end := billingapp.CurrentCycle(time.Now())
		inv, err := s.sys.Billing.PlatformGenerateInvoice(r.Context(), tenantID, start, end)
		if err != nil {
			writeError(w, err)
			return true
		}
		writeJSON(w, http.StatusCreated, billingapp.ToInvoiceView(inv))
		return true
	default:
		return false
	}
}
