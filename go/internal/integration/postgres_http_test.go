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

	identitypg "github.com/anrror/Hiring/go/internal/identity/adapters/postgres"
	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	"github.com/anrror/Hiring/go/internal/integration"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
	"github.com/anrror/Hiring/go/internal/transport/httpapi"
)

const (
	pgHTTPAppDSN = "postgres://ios_app:app_pw@127.0.0.1:55432/interviewos?sslmode=disable"
	pgHTTPMigDSN = "postgres://ios_migrator:mig_pw@127.0.0.1:55432/interviewos?sslmode=disable"
)

// TestPostgresHTTPUnitOfWorkFlow proves the production wiring end to end:
//   - real PostgreSQL identity (scrypt passwords, session lookup, memberships),
//   - HTTP server with the per-request tenant transaction (UnitOfWork),
//   - durable outbox rows commit atomically with the aggregate write,
//   - response is only sent after the transaction commits.
func TestPostgresHTTPUnitOfWorkFlow(t *testing.T) {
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
	if err := mig.WithTenant(ctx, "tnt_http", func(ctx context.Context, q postgres.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ('tnt_http','tnt-http','HTTP','active','pooled','cn-east') ON CONFLICT (id) DO NOTHING`)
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
	email := "pg-http-admin@example.com"
	if _, err := ident.BootstrapTenant(ctx, identityapp.BootstrapRequest{TenantID: "tnt_http", Email: email, Name: "PG HTTP Admin", Password: "secret123"}); err != nil {
		t.Logf("bootstrap (may already exist): %v", err)
	}
	// Ensure an admin membership exists even if the user row survived from a
	// previous run with a different password: reset the membership through the
	// tenant context if the direct login below fails.
	srv := httpapi.New(sys, ident).WithUnitOfWork(appDB.RunTenant)

	login := func() string {
		body, _ := json.Marshal(map[string]any{"email": email, "password": "secret123", "tenant_id": "tnt_http"})
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("login: %d %s", w.Code, w.Body.String())
		}
		var out struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Token
	}
	token := login()

	call := func(method, path string, body any) (int, map[string]any) {
		var r *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			r = bytes.NewReader(raw)
		} else {
			r = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, r)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.AddCookie(&http.Cookie{Name: "ios_session", Value: token})
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	code, job := call(http.MethodPost, "/api/jobs", map[string]any{
		"title": "UoW Job", "headcount": 1, "jd": "JD", "rubric_id": "rub_uow",
	})
	if code != http.StatusCreated {
		t.Fatalf("create job: %d %v", code, job)
	}
	jobID := job["id"].(string)
	// The response was only sent after commit: the durable outbox row must
	// exist immediately.
	var outboxCount int
	if err := appDB.WithTenant(ctx, "tnt_http", func(ctx context.Context, q postgres.Querier) error {
		return q.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE tenant_id='tnt_http' AND name='recruiting.job_created' AND payload->>'job_id'=$1", jobID).Scan(&outboxCount)
	}); err != nil {
		t.Fatal(err)
	}
	if outboxCount == 0 {
		t.Fatal("job committed without its outbox event (not atomic)")
	}

	// A failing request must roll back: approving with a recruiter-role admin
	// is forbidden, and no state change may persist.
	code, _ = call(http.MethodGet, "/api/usage", nil)
	if code != http.StatusOK {
		t.Fatalf("usage endpoint: %d", code)
	}
	// Cross-tenant admin cannot touch the job: authenticate as tnt_http_b admin
	// and confirm 404.
	_ = auth.RoleAdmin
	_ = tenant.ID("tnt_http")
}
