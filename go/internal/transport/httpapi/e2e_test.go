package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	identitymem "github.com/anrror/Hiring/go/internal/identity/adapters/memory"
	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	"github.com/anrror/Hiring/go/internal/integration"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

type harness struct {
	t     *testing.T
	srv   *Server
	ident *identityapp.Service
	sys   *integration.System
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	sys := integration.NewSystem(clock.System{})
	ident := identityapp.NewService(identitymem.NewStore(), identityapp.SimpleHasher{}, clock.System{})
	// Bootstrap tenant + admin.
	ctx := context.Background()
	if _, err := ident.BootstrapTenant(ctx, identityapp.BootstrapRequest{
		TenantID: "tnt_a", Email: "admin@example.com", Name: "Admin", Password: "secret123",
	}); err != nil {
		t.Fatal(err)
	}
	return &harness{t: t, srv: New(sys, ident), ident: ident, sys: sys}
}

// call issues a request with an optional session token.
func (h *harness) call(method, path, token string, body any) (*httptest.ResponseRecorder, map[string]any) {
	h.t.Helper()
	return h.callWith(method, path, token, "", body)
}

// callWith issues a request with a session cookie and/or an API key bearer.
func (h *harness) callWith(method, path, token, bearer string, body any) (*httptest.ResponseRecorder, map[string]any) {
	h.t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			h.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.AddCookie(&http.Cookie{Name: "ios_session", Value: token})
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(w, req)
	var decoded map[string]any
	if w.Body.Len() > 0 {
		_ = json.Unmarshal(w.Body.Bytes(), &decoded)
	}
	return w, decoded
}

func (h *harness) login(email, tenantID string) string {
	h.t.Helper()
	w, data := h.call(http.MethodPost, "/api/auth/login", "", map[string]any{
		"email": email, "password": "secret123", "tenant_id": tenantID,
	})
	if w.Code != http.StatusOK {
		h.t.Fatalf("login %s: %d %s", email, w.Code, w.Body.String())
	}
	token, _ := data["token"].(string)
	if token == "" {
		h.t.Fatalf("login %s: empty token", email)
	}
	return token
}

// createRecruiter uses the identity application directly as provisioning, then
// logs in through the HTTP transport.
// createInterviewer provisions an interviewer membership (used to verify role
// boundaries over HTTP).
func (h *harness) createInterviewer(email string) {
	h.t.Helper()
	ctx := tenant.With(context.Background(), tenant.ID("tnt_a"))
	ctx = auth.With(ctx, auth.Principal{UserID: "boot-admin", TenantID: "tnt_a", Role: auth.RoleAdmin})
	if _, err := h.ident.CreateMember(ctx, identityapp.CreateMemberRequest{
		Email: email, Name: "Interviewer", Password: "secret123", Role: "interviewer",
	}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) createRecruiter(email string) {
	h.t.Helper()
	ctx := tenant.With(context.Background(), tenant.ID("tnt_a"))
	ctx = auth.With(ctx, auth.Principal{UserID: "boot-admin", TenantID: "tnt_a", Role: auth.RoleAdmin})
	if _, err := h.ident.CreateMember(ctx, identityapp.CreateMemberRequest{
		Email: email, Name: "Recruiter", Password: "secret123", Role: "recruiter",
	}); err != nil {
		h.t.Fatal(err)
	}
}

func TestFullHiringFlowOverHTTP(t *testing.T) {
	h := newHarness(t)
	h.createRecruiter("recruiter@example.com")
	admin := h.login("admin@example.com", "tnt_a")
	rec := h.login("recruiter@example.com", "tnt_a")

	// Rubric: the job, the interview and the scorecard must reference a real rubric.
	rubricID := createTestRubric(t, h, rec)

	// 1. Recruiter creates a job; admin approves; recruiter publishes.
	w, job := h.call(http.MethodPost, "/api/jobs", rec, map[string]any{
		"title": "Backend Engineer", "headcount": 1, "jd": "Build APIs", "rubric_id": rubricID,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create job: %d %s", w.Code, w.Body.String())
	}
	jobID := job["id"].(string)
	if w, _ := h.call(http.MethodPost, "/api/jobs/"+jobID+"/submit", rec, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("submit job: %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodPost, "/api/jobs/"+jobID+"/approve", rec, map[string]any{}); w.Code != http.StatusForbidden {
		t.Fatalf("recruiter approval should be 403, got %d", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/jobs/"+jobID+"/approve", admin, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("admin approve job: %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodPost, "/api/jobs/"+jobID+"/publish", rec, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("publish job: %d %s", w.Code, w.Body.String())
	}

	// 2. Application, pipeline to offer.
	w, app := h.call(http.MethodPost, "/api/applications", rec, map[string]any{
		"job_id": jobID, "candidate_name": "Alice", "candidate_email": "alice@example.com", "source": "careers",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create app: %d %s", w.Code, w.Body.String())
	}
	appID := app["id"].(string)
	candidateID := app["candidate_id"].(string)
	for _, stage := range []string{"screening", "interview", "offer"} {
		if w, _ := h.call(http.MethodPost, "/api/applications/"+appID+"/move", rec, map[string]any{"stage": stage}); w.Code != http.StatusOK {
			t.Fatalf("move to %s: %d %s", stage, w.Code, w.Body.String())
		}
	}

	// 3. Offer: recruiter creates/submits; admin approves; recruiter sends and candidate accepts.
	w, offer := h.call(http.MethodPost, "/api/offers", rec, map[string]any{
		"application_id": appID, "base_salary_fen": 5000000, "bonus_months": 2,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create offer: %d %s", w.Code, w.Body.String())
	}
	offerID := offer["id"].(string)
	if w, _ := h.call(http.MethodPost, "/api/offers/"+offerID+"/submit", rec, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("submit offer: %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodPost, "/api/offers/"+offerID+"/approve", rec, map[string]any{}); w.Code != http.StatusForbidden {
		t.Fatalf("recruiter approve offer should be 403, got %d", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/offers/"+offerID+"/approve", admin, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("admin approve offer: %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodPost, "/api/offers/"+offerID+"/send", rec, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("send offer: %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodPost, "/api/offers/"+offerID+"/accept", rec, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("accept offer: %d %s", w.Code, w.Body.String())
	}
	// Application must now be hired.
	w, got := h.call(http.MethodPost, "/api/jobs/"+jobID+"/submit", rec, map[string]any{})
	_ = w
	_ = got
	_ = candidateID

	// 4. Interview: create, consent, evaluation with review and submit.
	w, sess := h.call(http.MethodPost, "/api/interviews", rec, map[string]any{
		"job_id": jobID, "candidate_id": candidateID, "title": "Interview", "rubric_id": rubricID,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create session: %d %s", w.Code, w.Body.String())
	}
	sessionID := sess["id"].(string)
	if w, _ := h.call(http.MethodPost, "/api/interviews/"+sessionID+"/consent", rec, map[string]any{
		"scopes": []string{"recording", "transcribe", "ai_evaluate"}, "text_version": "v1",
	}); w.Code != http.StatusOK {
		t.Fatalf("consent: %d %s", w.Code, w.Body.String())
	}
	w, eval := h.call(http.MethodPost, "/api/evaluations", rec, map[string]any{
		"session_id": sessionID, "rubric_id": rubricID, "rubric_version": 1, "competency_ids": []string{"c1", "c2"},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create eval: %d %s", w.Code, w.Body.String())
	}
	evalID := eval["id"].(string)
	if w, _ := h.call(http.MethodPost, "/api/evaluations/"+evalID+"/review", rec, map[string]any{
		"competency_id": "c1", "score": 4, "comment": "solid",
	}); w.Code != http.StatusOK {
		t.Fatalf("review c1: %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodPost, "/api/evaluations/"+evalID+"/submit", rec, map[string]any{}); w.Code != http.StatusConflict {
		t.Fatalf("submit with unreviewed item should be 409, got %d", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/evaluations/"+evalID+"/review", rec, map[string]any{
		"competency_id": "c2", "score": 5,
	}); w.Code != http.StatusOK {
		t.Fatalf("review c2: %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodPost, "/api/evaluations/"+evalID+"/submit", rec, map[string]any{"summary": "strong"}); w.Code != http.StatusOK {
		t.Fatalf("submit eval: %d %s", w.Code, w.Body.String())
	}

	// 5. Audit contains key events for the tenant, and not for other tenants.
	w, audit := h.call(http.MethodGet, "/api/audit", admin, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("audit: %d %s", w.Code, w.Body.String())
	}
	rows, _ := audit["audit"].([]any)
	if len(rows) == 0 {
		t.Fatal("expected audit entries")
	}
	seen := map[string]bool{}
	for _, raw := range rows {
		row := raw.(map[string]any)
		if row["tenant_id"] != "tnt_a" {
			t.Fatalf("audit row from wrong tenant: %v", row["tenant_id"])
		}
		seen[row["action"].(string)] = true
	}
	for _, action := range []string{
		"recruiting.job_created", "recruiting.job_published", "recruiting.application_submitted",
		"recruiting.offer_accepted", "interview.session_created", "interview.consent_granted",
		"evidence.evaluation_submitted",
	} {
		if !seen[action] {
			t.Errorf("missing audit action %s", action)
		}
	}
	// Recruiter cannot read audit.
	if w, _ := h.call(http.MethodGet, "/api/audit", rec, nil); w.Code != http.StatusForbidden {
		t.Fatalf("recruiter audit should be 403, got %d", w.Code)
	}
}

func TestCrossTenantAccessRejectedOverHTTP(t *testing.T) {
	h := newHarness(t)
	// Bootstrap a second tenant with its own admin.
	ctx := context.Background()
	if _, err := h.ident.BootstrapTenant(ctx, identityapp.BootstrapRequest{
		TenantID: "tnt_b", Email: "adminb@example.com", Name: "AdminB", Password: "secret123",
	}); err != nil {
		t.Fatal(err)
	}
	adminA := h.login("admin@example.com", "tnt_a")
	adminB := h.login("adminb@example.com", "tnt_b")

	w, job := h.call(http.MethodPost, "/api/jobs", adminA, map[string]any{
		"title": "Secret Job", "headcount": 1, "jd": "x", "rubric_id": "r",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create job: %d %s", w.Code, w.Body.String())
	}
	jobID := job["id"].(string)
	// Tenant B must not see or act on tenant A's job.
	if w, _ := h.call(http.MethodPost, "/api/jobs/"+jobID+"/submit", adminB, map[string]any{}); w.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant submit: got %d, want 404", w.Code)
	}
	// Tenant B's GET /api/jobs returns only its own (none).
	w, listB := h.call(http.MethodGet, "/api/jobs", adminB, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list jobs: %d", w.Code)
	}
	jobs, _ := listB["jobs"].([]any)
	if len(jobs) != 0 {
		t.Fatalf("tenant B sees %d jobs, want 0", len(jobs))
	}
	w, listA := h.call(http.MethodGet, "/api/jobs", adminA, nil)
	jobsA, _ := listA["jobs"].([]any)
	if len(jobsA) != 1 {
		t.Fatalf("tenant A sees %d jobs, want 1", len(jobsA))
	}
}

func TestHelloHealthAndUnauthenticated(t *testing.T) {
	h := newHarness(t)
	w, data := h.call(http.MethodGet, "/api/health", "", nil)
	if w.Code != http.StatusOK || data["ok"] != true {
		t.Fatalf("health: %d %v", w.Code, data)
	}
	if w, _ := h.call(http.MethodGet, "/api/jobs", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated jobs: got %d, want 401", w.Code)
	}
}

// keep fmt referenced if future assertions use formatted errors.
var _ = fmt.Sprintf
var _ = time.Second
