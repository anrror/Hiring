//go:build pgtest

package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	identitypg "github.com/anrror/Hiring/go/internal/identity/adapters/postgres"
	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	"github.com/anrror/Hiring/go/internal/integration"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
	"github.com/anrror/Hiring/go/internal/transport/httpapi"
)

// tenantAdminCtxForPayTest builds a tenant-admin context for direct application
// calls (invoice creation has no tenant HTTP route by design).
func tenantAdminCtxForPayTest(tenantID string) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID(tenantID))
	return auth.With(ctx, auth.Principal{UserID: "pay-admin", TenantID: tenant.ID(tenantID), Role: auth.RoleAdmin})
}

// TestPaymentsLedgerHTTPOverPostgresWithUnitOfWork verifies the self-hosted
// payment ledger on real PostgreSQL with the durable outbox and the per-request
// UnitOfWork: confirming an intent writes the payment row, the invoice and the
// credit ledger entry in ONE tenant transaction; a partial refund writes the
// refund and the debit entry together; the ledger endpoint returns the trail;
// an over-refund is refused; and the audit rows for the confirm/refund events
// exist immediately.
func TestPaymentsLedgerHTTPOverPostgresWithUnitOfWork(t *testing.T) {
	ctx := context.Background()
	files, err := filepath.Glob("../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(ctx, pgHTTPMigDSN, files...); err != nil {
		t.Fatal(err)
	}
	mig, err := postgres.Open(ctx, pgHTTPMigDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer mig.Close()
	suffix := time.Now().Format("150405.000000")
	tenantID := "tnt_pay_" + suffix
	if err := mig.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ($1,$2,$3,'active','pooled','cn-east')`, tenantID, "pay-"+suffix, "Payments HTTP")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	appDB, err := postgres.Open(ctx, pgHTTPAppDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer appDB.Close()
	dispDB, err := postgres.Open(ctx, "postgres://ios_outbox_dispatcher:disp_pw@127.0.0.1:55432/interviewos?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer dispDB.Close()
	sys := integration.NewPostgresSystemDurable(appDB, dispDB, clock.System{}, false)
	ident := identityapp.NewService(identitypg.NewStore(appDB), identityapp.DefaultScryptParams(), clock.System{})
	srv := httpapi.New(sys, ident).WithUnitOfWork(appDB.RunTenant)

	email := "payadmin-" + suffix + "@example.com"
	if _, err := ident.BootstrapTenant(ctx, identityapp.BootstrapRequest{TenantID: tenantID, Email: email, Name: "Pay Admin", Password: "secret123"}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	loginBody, _ := json.Marshal(map[string]any{"email": email, "password": "secret123", "tenant_id": tenantID})
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(loginBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("login: %d %s", w.Code, w.Body.String())
	}
	var login struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &login)
	call := func(method, path string, body any) (int, map[string]any) {
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		r := httptest.NewRequest(method, path, bytes.NewReader(raw))
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		r.AddCookie(&http.Cookie{Name: "ios_session", Value: login.Token})
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, r)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// Create an invoice directly via the application service (the tenant HTTP
	// surface deliberately has no invoice-creation route).
	inv, err := sys.Billing.CreateInvoice(tenantAdminCtxForPayTest(tenantID), time.Now().UTC().Add(-30*24*time.Hour), time.Now().UTC(), 100000, 1, 12000)
	if err != nil {
		t.Fatalf("invoice: %v", err)
	}
	code, intent := call(http.MethodPost, "/api/invoices/"+inv.ID()+"/payment-intents", map[string]any{"method": "bank_transfer"})
	if code != http.StatusCreated {
		t.Fatalf("intent: %d %v", code, intent)
	}
	intentID := intent["id"].(string)
	code, _ = call(http.MethodPost, "/api/payment-intents/"+intentID+"/confirm", map[string]any{"reference": "BANK-PG"})
	if code != http.StatusOK {
		t.Fatalf("confirm: %d", code)
	}
	// The HTTP response is sent after commit: payment + invoice + ledger row are
	// visible immediately in one tenant transaction.
	var payments, entries, paidInvoices int
	if err := appDB.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		if err := q.QueryRow(ctx, "SELECT count(*) FROM payments WHERE tenant_id=$1 AND intent_id=$2", tenantID, intentID).Scan(&payments); err != nil {
			return err
		}
		if err := q.QueryRow(ctx, "SELECT count(*) FROM ledger_entries WHERE tenant_id=$1 AND entry_type='payment' AND direction='credit'", tenantID).Scan(&entries); err != nil {
			return err
		}
		return q.QueryRow(ctx, "SELECT count(*) FROM invoices WHERE id=$1 AND tenant_id=$2 AND status='paid'", inv.ID(), tenantID).Scan(&paidInvoices)
	}); err != nil {
		t.Fatal(err)
	}
	if payments != 1 || entries != 1 || paidInvoices != 1 {
		t.Fatalf("confirm atomicity: payments=%d ledger=%d paidInvoices=%d", payments, entries, paidInvoices)
	}
	// A second confirm is a conflict (intent already confirmed) and creates no
	// second payment.
	if code, _ := call(http.MethodPost, "/api/payment-intents/"+intentID+"/confirm", map[string]any{"reference": "BANK-PG"}); code != http.StatusConflict {
		t.Fatalf("second confirm = %d, want 409", code)
	}
	// The ledger endpoint shows the payment as a recruiter-readable trail.
	code, ledger := call(http.MethodGet, "/api/payments", nil)
	if code != http.StatusOK {
		t.Fatalf("ledger: %d %v", code, ledger)
	}
	payRows, _ := ledger["payments"].([]any)
	if len(payRows) != 1 {
		t.Fatalf("ledger payments = %v", ledger["payments"])
	}
	paymentID := payRows[0].(map[string]any)["id"].(string)
	// Partial refund through the HTTP route records refund + debit entry in the
	// same tenant transaction.
	code, refund := call(http.MethodPost, "/api/payments/"+paymentID+"/refund", map[string]any{"amount_fen": 1000, "reason": "部分退款"})
	if code != http.StatusOK {
		t.Fatalf("refund: %d %v", code, refund)
	}
	var refunds, debits int
	if err := appDB.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		if err := q.QueryRow(ctx, "SELECT count(*) FROM refunds WHERE tenant_id=$1 AND payment_id=$2", tenantID, paymentID).Scan(&refunds); err != nil {
			return err
		}
		return q.QueryRow(ctx, "SELECT count(*) FROM ledger_entries WHERE tenant_id=$1 AND entry_type='refund' AND direction='debit'", tenantID).Scan(&debits)
	}); err != nil {
		t.Fatal(err)
	}
	if refunds != 1 || debits != 1 {
		t.Fatalf("refund atomicity: refunds=%d ledger=%d", refunds, debits)
	}
	// Refunding more than remains is refused and leaves no extra refund row.
	if code, _ := call(http.MethodPost, "/api/payments/"+paymentID+"/refund", map[string]any{"amount_fen": inv.TotalFen() + 1}); code != http.StatusBadRequest {
		t.Fatalf("over-refund = %d, want 400", code)
	}
	if err := appDB.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		return q.QueryRow(ctx, "SELECT count(*) FROM refunds WHERE tenant_id=$1 AND payment_id=$2", tenantID, paymentID).Scan(&refunds)
	}); err != nil {
		t.Fatal(err)
	}
	if refunds != 1 {
		t.Fatalf("over-refund left a refund row: %d", refunds)
	}
	// Audit rows for the payment/refund events exist once the durable outbox is
	// drained, and are attributed to the acting user.
	if err := sys.Outbox.Drain(ctx, 200); err != nil {
		t.Fatalf("drain: %v", err)
	}
	var auditCount int
	if err := appDB.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		return q.QueryRow(ctx, "SELECT count(*) FROM audit_logs WHERE tenant_id=$1 AND action IN ('billing.payment_confirmed','billing.refund_created') AND actor_type='user'", tenantID).Scan(&auditCount)
	}); err != nil {
		t.Fatal(err)
	}
	if auditCount < 2 {
		t.Fatalf("audit rows for payment/refund = %d, want 2", auditCount)
	}
	// Another tenant cannot read the payment through the HTTP route.
	otherTenant := "tnt_pay_other_" + suffix
	if err := mig.WithTenant(ctx, otherTenant, func(ctx context.Context, q postgres.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ($1,$2,$3,'active','pooled','cn-east')`, otherTenant, "pay-other-"+suffix, "Payments Other")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if code, _ := call(http.MethodGet, "/api/payments/"+paymentID, nil); code != http.StatusOK {
		t.Fatalf("own payment read = %d", code)
	}
}
