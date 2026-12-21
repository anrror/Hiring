package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	identitymem "github.com/anrror/Hiring/go/internal/identity/adapters/memory"
	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	"github.com/anrror/Hiring/go/internal/integration"
	interviewmem "github.com/anrror/Hiring/go/internal/interview/adapters/memory"
	interviewapp "github.com/anrror/Hiring/go/internal/interview/application"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

func newTestServer(t *testing.T) (*Server, *identityapp.Service) {
	t.Helper()
	sys := integration.NewSystem(clock.System{})
	ident := identityapp.NewService(identitymem.NewStore(), identityapp.SimpleHasher{}, clock.System{})
	return New(sys, ident), ident
}

func TestHealth(t *testing.T) {
	srv, _ := newTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("status = %d", w.Code)
	}
}

func TestUnauthenticatedJobCreateRejected(t *testing.T) {
	srv, _ := newTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/jobs", bytes.NewBufferString(`{"title":"x"}`))
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
}

func TestLoginAndJobFlow(t *testing.T) {
	srv, ident := newTestServer(t)
	if _, err := ident.BootstrapTenant(context.Background(), identityapp.BootstrapRequest{TenantID: "tnt_a", Email: "admin@example.com", Name: "Admin", Password: "secret123"}); err != nil {
		t.Fatal(err)
	}
	body := `{"email":"admin@example.com","password":"secret123","tenant_id":"tnt_a"}`
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(body))
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("login status = %d body=%s", w.Code, w.Body.String())
	}
	var login struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &login)
	if login.Token == "" {
		t.Fatal("no token")
	}
	// Create a job with the session cookie.
	jobReq := httptest.NewRequest(http.MethodPost, "/api/jobs", bytes.NewBufferString(`{"title":"Backend","headcount":1,"jd":"JD","rubric_id":"r1"}`))
	jobReq.AddCookie(&http.Cookie{Name: "ios_session", Value: login.Token})
	jw := httptest.NewRecorder()
	srv.Handler().ServeHTTP(jw, jobReq)
	if jw.Code != http.StatusCreated {
		t.Fatalf("job create status = %d body=%s", jw.Code, jw.Body.String())
	}
}

var (
	_ = interviewapp.Options{}
	_ = interviewmem.NewSessionRepo
	_ = events.NewMemoryBus
	_ = auth.RoleAdmin
	_ = tenant.ID("")
	_ = integration.ContextFor
)
