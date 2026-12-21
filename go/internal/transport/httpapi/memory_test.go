package httpapi

import (
	"context"
	"net/http"
	"testing"

	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
)

// TestMemoryOverHTTP verifies the Hiring Memory HTTP contract: recruiter
// create/list/patch, tenant scoping, role matrix (interviewer/observer denied,
// auditor read-only), machine credentials fail closed, unknown kind 400.
func TestMemoryOverHTTP(t *testing.T) {
	h := newHarness(t)
	admin := h.login("admin@example.com", "tnt_a")
	h.createRecruiter("recruiter@example.com")
	rec := h.login("recruiter@example.com", "tnt_a")
	h.createRoleMember("interviewer@example.com", "interviewer")
	itv := h.login("interviewer@example.com", "tnt_a")
	h.createRoleMember("auditor@example.com", "auditor")
	aud := h.login("auditor@example.com", "tnt_a")

	// Recruiter creates an evidence rule.
	w, created := h.call(http.MethodPost, "/api/hiring-memory", rec, map[string]any{
		"kind": "evidence_rule", "title": "证据规则", "content": "没有原话证据不得给分。",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create memory: %d %s", w.Code, w.Body.String())
	}
	id, _ := created["id"].(string)
	if id == "" || created["active"] != true || created["kind"] != "evidence_rule" {
		t.Fatalf("created = %v", created)
	}
	// Unknown kind is a validation error, not coerced to note.
	if w, _ := h.call(http.MethodPost, "/api/hiring-memory", rec, map[string]any{"kind": "nonsense", "title": "T", "content": "C"}); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown kind = %d, want 400", w.Code)
	}
	// Admin and auditor may list; interviewer is denied.
	for _, tc := range []struct {
		name  string
		token string
		want  int
	}{
		{"admin", admin, http.StatusOK},
		{"recruiter", rec, http.StatusOK},
		{"auditor", aud, http.StatusOK},
		{"interviewer", itv, http.StatusForbidden},
	} {
		if w, _ := h.call(http.MethodGet, "/api/hiring-memory", tc.token, nil); w.Code != tc.want {
			t.Fatalf("%s list = %d, want %d", tc.name, w.Code, tc.want)
		}
	}
	// Auditor may read detail but not write.
	if w, _ := h.call(http.MethodGet, "/api/hiring-memory/"+id, aud, nil); w.Code != http.StatusOK {
		t.Fatalf("auditor detail = %d", w.Code)
	}
	if w, _ := h.call(http.MethodPatch, "/api/hiring-memory/"+id, aud, map[string]any{"active": false}); w.Code != http.StatusForbidden {
		t.Fatalf("auditor patch = %d, want 403", w.Code)
	}
	// Recruiter deactivates; detail reflects it.
	if w, upd := h.call(http.MethodPatch, "/api/hiring-memory/"+id, rec, map[string]any{"active": false}); w.Code != http.StatusOK || upd["active"] != false {
		t.Fatalf("patch = %d %v", w.Code, upd)
	}
	if w, _ := h.call(http.MethodGet, "/api/hiring-memory/mem_missing", rec, nil); w.Code != http.StatusNotFound {
		t.Fatalf("missing detail = %d, want 404", w.Code)
	}
	// Machine credentials have no memory scope.
	key, err := h.ident.CreateAPIKey(serverAdminCtx(), "memory-key", []string{"jobs:read", "agent:read"}, 3600*1e9)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := h.callWith(http.MethodGet, "/api/hiring-memory", "", key.RawKey, nil); w.Code != http.StatusForbidden {
		t.Fatalf("machine list memory = %d, want 403", w.Code)
	}
}

// TestMemoryTenantScopeOverHTTP verifies a second tenant cannot read another
// tenant's memory through the HTTP surface.
func TestMemoryTenantScopeOverHTTP(t *testing.T) {
	h := newHarness(t)
	if _, err := h.ident.BootstrapTenant(context.Background(), identityapp.BootstrapRequest{
		TenantID: "tnt_b", Email: "admin-b@example.com", Name: "AdminB", Password: "secret123",
	}); err != nil {
		t.Fatal(err)
	}
	adminA := h.login("admin@example.com", "tnt_a")
	adminB := h.login("admin-b@example.com", "tnt_b")
	w, created := h.call(http.MethodPost, "/api/hiring-memory", adminA, map[string]any{"kind": "note", "title": "A", "content": "B"})
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	id, _ := created["id"].(string)
	if w, _ := h.call(http.MethodGet, "/api/hiring-memory/"+id, adminB, nil); w.Code != http.StatusNotFound {
		t.Fatalf("tenant B detail = %d, want 404", w.Code)
	}
	if w, list := h.call(http.MethodGet, "/api/hiring-memory", adminB, nil); w.Code != http.StatusOK {
		t.Fatalf("tenant B list = %d", w.Code)
	} else if rows, _ := list["memory"].([]any); len(rows) != 0 {
		t.Fatalf("tenant B saw %d memory rows", len(rows))
	}
}
