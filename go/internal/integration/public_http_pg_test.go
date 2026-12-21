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
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/anrror/Hiring/go/internal/transport/httpapi"
)

// TestPublicCareersHTTPOverPostgresWithUnitOfWork verifies on real PostgreSQL
// with the durable outbox and the per-request UnitOfWork: an unauthenticated
// public apply resolves the tenant (slug) outside a session, opens that
// tenant's transaction, and commits candidate + application + consent + outbox
// atomically. The submitted event must exist in the outbox immediately (same
// transaction) and the duplicate apply must be 409.
func TestPublicCareersHTTPOverPostgresWithUnitOfWork(t *testing.T) {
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
	// Fresh tenant per run so repeated runs are idempotent.
	slug := "pub-http-" + time.Now().Format("150405.000000")
	tenantID := "tnt_pubhttp_" + time.Now().Format("150405.000000")
	if err := mig.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ($1,$2,$3,'active','pooled','cn-east')`, tenantID, slug, "Public HTTP")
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
	srv := httpapi.New(sys, ident).WithUnitOfWork(appDB.RunTenant).WithPublicTenantResolver(sys.ResolvePublicTenantID)

	// Publish a recruiting job directly through the application using a seeded
	// admin membership for this tenant.
	email := "pubadmin-" + slug + "@example.com"
	if _, err := ident.BootstrapTenant(ctx, identityapp.BootstrapRequest{TenantID: tenantID, Email: email, Name: "Public Admin", Password: "secret123"}); err != nil {
		t.Fatalf("bootstrap admin: %v", err)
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
	code, job := call(http.MethodPost, "/api/jobs", map[string]any{"title": "PG Public Role", "headcount": 1, "jd": "JD", "rubric_id": "rub_1"})
	if code != http.StatusCreated {
		t.Fatalf("create job: %d %v", code, job)
	}
	jobID, _ := job["id"].(string)
	for _, action := range []string{"submit", "approve", "publish"} {
		if code, _ := call(http.MethodPost, "/api/jobs/"+jobID+"/"+action, map[string]any{}); code != http.StatusOK {
			t.Fatalf("%s job: %d", action, code)
		}
	}

	// Anonymous public calls carry no session cookie.
	public := func(method, path string, body any) (int, map[string]any) {
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		r := httptest.NewRequest(method, path, bytes.NewReader(raw))
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, r)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	if code, view := public(http.MethodGet, "/api/public/careers/"+slug, nil); code != http.StatusOK || len(view["jobs"].([]any)) != 1 {
		t.Fatalf("public careers: %d %v", code, view)
	}
	code, applied := public(http.MethodPost, "/api/public/careers/"+slug+"/jobs/"+jobID+"/apply", map[string]any{
		"name": "PG Public Person", "email": "pg-public@example.com", "consent": "granted", "resume_text": "cv",
	})
	if code != http.StatusCreated {
		t.Fatalf("public apply: %d %v", code, applied)
	}
	appID, _ := applied["application_id"].(string)
	// The public application's writes must be in the same committed transaction:
	// the outbox row is immediately present and the consent row exists.
	var outboxCount, consentCount int
	if err := appDB.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		if err := q.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE tenant_id=$1 AND name='recruiting.application_public_submitted' AND payload->>'application_id'=$2", tenantID, appID).Scan(&outboxCount); err != nil {
			return err
		}
		return q.QueryRow(ctx, "SELECT count(*) FROM applicant_consents WHERE tenant_id=$1 AND application_id=$2", tenantID, appID).Scan(&consentCount)
	}); err != nil {
		t.Fatal(err)
	}
	if outboxCount != 1 || consentCount != 1 {
		t.Fatalf("public apply atomicity: outbox=%d consent=%d", outboxCount, consentCount)
	}
	// The audit event is attributed to the candidate after drain.
	if err := sys.Outbox.Drain(ctx, 200); err != nil {
		t.Fatalf("drain: %v", err)
	}
	// Duplicate public apply is 409.
	if code, dup := public(http.MethodPost, "/api/public/careers/"+slug+"/jobs/"+jobID+"/apply", map[string]any{
		"name": "PG Public Person", "email": "pg-public@example.com", "consent": "granted",
	}); code != http.StatusConflict {
		t.Fatalf("duplicate public apply = %d %v", code, dup)
	}
	// A fresh tenant slug that doesn't exist is 404 through the real resolver.
	if code, _ := public(http.MethodGet, "/api/public/careers/no-such-"+slug, nil); code != http.StatusNotFound {
		t.Fatalf("unknown tenant = %d, want 404", code)
	}
}
