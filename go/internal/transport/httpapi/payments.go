package httpapi

import (
	"net/http"
	"strings"

	gobilling "github.com/anrror/Hiring/go/internal/billing/application"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
)

// Self-hosted payment ledger HTTP surface (no third-party gateway).
//
//   GET  /api/payments                       tenant money trail: intents,
//                                            payments, refunds, ledger
//   GET  /api/payments/{id}                  one payment
//   POST /api/payments/{id}/refund           tenant admin refunds (partials ok)
//   GET  /api/payments/intents/{id}          the payment recorded for an intent
//
// Every route requires a tenant admin or recruiter except refund, which is an
// internal finance action requiring the tenant admin. No machine scope reaches
// these routes (fail closed in scope.go). The Node product's /api/payments
// returns intents/payments/refunds/ledger; the Go route keeps that shape.

func paymentPayload(p gobilling.PaymentView) map[string]any {
	return map[string]any{"id": p.ID, "invoice_id": p.InvoiceID, "intent_id": p.IntentID, "amount_fen": p.AmountFen,
		"method": p.Method, "status": p.Status, "reference": p.Reference, "created_by": p.CreatedBy, "created_at": p.CreatedAt}
}

func refundPayload(r gobilling.RefundView) map[string]any {
	return map[string]any{"id": r.ID, "payment_id": r.PaymentID, "amount_fen": r.AmountFen, "reason": r.Reason,
		"created_by": r.CreatedBy, "created_at": r.CreatedAt}
}

func (s *Server) handlePayments(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	view, err := s.sys.Billing.ListPaymentsLedger(r.Context(), queryLimit(r, 100, 500))
	if err != nil {
		writeError(w, err)
		return
	}
	intents := make([]map[string]any, 0, len(view.Intents))
	for _, i := range view.Intents {
		intents = append(intents, map[string]any{"id": i.ID, "invoice_id": i.InvoiceID, "amount_fen": i.AmountFen,
			"status": i.Status, "method": i.Method, "reference": i.Reference, "created_at": i.CreatedAt, "confirmed_at": i.ConfirmedAt})
	}
	payments := make([]map[string]any, 0, len(view.Payments))
	for _, p := range view.Payments {
		payments = append(payments, paymentPayload(p))
	}
	refunds := make([]map[string]any, 0, len(view.Refunds))
	for _, rf := range view.Refunds {
		refunds = append(refunds, refundPayload(rf))
	}
	ledger := make([]map[string]any, 0, len(view.Ledger))
	for _, e := range view.Ledger {
		ledger = append(ledger, map[string]any{"id": e.ID, "entry_type": e.EntryType, "amount_fen": e.AmountFen,
			"direction": e.Direction, "reference": e.Reference, "metadata": e.Metadata, "created_at": e.CreatedAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"intents": intents, "payments": payments, "refunds": refunds, "ledger": ledger})
}

// handlePaymentAction serves GET /api/payments/{id} and
// POST /api/payments/{id}/refund. "intents" is not a payment id, so the
// intent-payment lookup lives on its own prefix (handlePaymentIntentPayment).
func (s *Server) handlePaymentAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/payments/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	if parts[0] == "intents" {
		if len(parts) != 2 || r.Method != http.MethodGet {
			writeError(w, apperr.NotFound("route not found"))
			return
		}
		pay, err := s.sys.Billing.PaymentForIntent(r.Context(), parts[1])
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": pay.ID(), "invoice_id": pay.InvoiceID(), "intent_id": pay.IntentID(),
			"amount_fen": pay.AmountFen(), "method": pay.Method(), "status": pay.Status(), "reference": pay.Reference(), "created_at": pay.CreatedAt()})
		return
	}
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		pay, err := s.sys.Billing.GetPayment(r.Context(), parts[0])
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, paymentPayload(*pay))
	case len(parts) == 2 && parts[1] == "refund" && r.Method == http.MethodPost:
		var body struct {
			AmountFen int64  `json:"amount_fen"`
			Reason    string `json:"reason"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		refund, err := s.sys.Billing.RefundPayment(r.Context(), parts[0], body.AmountFen, body.Reason)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, refundPayload(*refund))
	default:
		writeError(w, apperr.NotFound("route not found"))
	}
}
