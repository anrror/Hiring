package httpapi

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// rawCall issues a request without JSON decoding (CSV responses have no JSON
// body), optionally with a session cookie.
func (h *harness) rawCall(method, path, token string) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(nil))
	if token != "" {
		req.AddCookie(&http.Cookie{Name: "ios_session", Value: token})
	}
	w := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(w, req)
	return w
}

func (h *harness) rawCallWithBearer(method, path, bearer string) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(nil))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(w, req)
	return w
}

// TestAuditExportOverHTTP verifies GET /api/audit/export: admins and auditors
// receive a CSV attachment with the tenant's chain (starting with the UTF-8 BOM
// and the column header), the export records audit.exported, recruiters and
// machine keys are refused, and the action filter applies a prefix match.
func TestAuditExportOverHTTP(t *testing.T) {
	h := newHarness(t)
	admin := h.login("admin@example.com", "tnt_a")
	h.createAuditor("auditor@example.com")
	auditor := h.login("auditor@example.com", "tnt_a")
	h.createRecruiter("rec@example.com")
	rec := h.login("rec@example.com", "tnt_a")

	// Produce a couple of audited events through the API.
	if w, _ := h.call(http.MethodPost, "/api/rubrics", rec, map[string]any{
		"name": "Export Rubric", "competencies": []map[string]any{
			{"id": "c1", "name": "Problem solving", "anchors": map[string]string{"1": "poor", "2": "weak", "3": "ok", "4": "good", "5": "excellent"}},
		},
	}); w.Code != http.StatusCreated {
		t.Fatalf("rubric: %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodPost, "/api/jobs", rec, map[string]any{"title": "Export Job", "headcount": 1, "jd": "JD"}); w.Code != http.StatusCreated {
		t.Fatalf("job: %d %s", w.Code, w.Body.String())
	}

	// Admin exports: CSV attachment, BOM, header, seeded rows.
	w := h.rawCall(http.MethodGet, "/api/audit/export", admin)
	if w.Code != http.StatusOK {
		t.Fatalf("export: %d %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("content type = %q", ct)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, "interviewos-audit-") {
		t.Fatalf("content disposition = %q", cd)
	}
	body := w.Body.String()
	if !strings.HasPrefix(body, "\uFEFF") {
		t.Fatal("export missing BOM")
	}
	lines := strings.Split(strings.TrimSuffix(strings.TrimPrefix(body, "\uFEFF"), "\r\n"), "\r\n")
	if len(lines) < 3 {
		t.Fatalf("export lines = %d", len(lines))
	}
	if lines[0] != "time,action,actor_type,actor_id,entity_type,entity_id,tenant_id,metadata" {
		t.Fatalf("header = %q", lines[0])
	}
	if !strings.Contains(body, "interview.rubric_created") || !strings.Contains(body, "recruiting.job_created") {
		t.Fatalf("export missing expected rows:\n%s", body)
	}
	// The export is audited as audit.exported.
	w, audit := h.call(http.MethodGet, "/api/audit", admin, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("audit: %d", w.Code)
	}
	foundExported := false
	for _, raw := range audit["audit"].([]any) {
		row := raw.(map[string]any)
		if row["action"] == "audit.exported" {
			foundExported = true
			if row["entity_type"] != "audit_log" {
				t.Fatalf("audit.exported entity = %v", row["entity_type"])
			}
		}
	}
	if !foundExported {
		t.Fatal("audit.exported not recorded")
	}
	// Auditor may export too; an action prefix filters rows.
	w = h.rawCall(http.MethodGet, "/api/audit/export?action=recruiting.job_", auditor)
	if w.Code != http.StatusOK {
		t.Fatalf("auditor filtered export: %d %s", w.Code, w.Body.String())
	}
	for _, line := range strings.Split(strings.TrimPrefix(w.Body.String(), "\uFEFF"), "\r\n")[1:] {
		if line == "" {
			continue
		}
		if !strings.Contains(line, "recruiting.job_") || strings.Contains(line, "recruiting.rubric_") {
			t.Fatalf("filter leaked a non-matching row: %q", line)
		}
	}
	// Recruiter cannot export; machine credentials have no audit scope.
	if w := h.rawCall(http.MethodGet, "/api/audit/export", rec); w.Code != http.StatusForbidden {
		t.Fatalf("recruiter export = %d, want 403", w.Code)
	}
	key, err := h.ident.CreateAPIKey(serverAdminCtx(), "all scopes", []string{"jobs:read", "evaluations:read", "agent:read", "interviews:read"}, 3600*1e9)
	if err != nil {
		t.Fatal(err)
	}
	if w := h.rawCallWithBearer(http.MethodGet, "/api/audit/export", key.RawKey); w.Code != http.StatusForbidden {
		t.Fatalf("machine export = %d, want 403", w.Code)
	}
	// Unauthenticated export is 401.
	if w := h.rawCall(http.MethodGet, "/api/audit/export", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous export = %d, want 401", w.Code)
	}
}
