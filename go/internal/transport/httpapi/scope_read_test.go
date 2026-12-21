package httpapi

import (
	"net/http"
	"testing"
	"time"
)

// TestReadScopesCannotBeCoveredByWrite verifies the fail-closed scope map after
// the new read endpoints: evaluations:read and agent:read are distinct from
// the write scopes, every read route requires them, and unknown routes stay
// unreachable for machine keys.
func TestReadScopesCannotBeCoveredByWrite(t *testing.T) {
	h := newHarness(t)
	admin := h.login("admin@example.com", "tnt_a")
	// One key with every write scope but no read scope for evaluations/agents.
	writeKey, err := h.ident.CreateAPIKey(serverAdminCtx(), "write only",
		[]string{"evaluations:write", "agent:write", "interviews:write"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// Create a minimal session + rubric so the paths are meaningful.
	rec := admin
	rubricID := createTestRubric(t, h, rec)
	w, sess := h.call(http.MethodPost, "/api/interviews", rec, map[string]any{"candidate_id": "c1", "rubric_id": rubricID})
	if w.Code != http.StatusCreated {
		t.Fatalf("interview: %d", w.Code)
	}
	sid := sess["id"].(string)
	if w, _ := h.call(http.MethodPost, "/api/interviews/"+sid+"/consent", rec, map[string]any{
		"scopes": []string{"recording", "transcribe", "ai_evaluate"}, "text_version": "v1",
	}); w.Code != http.StatusOK {
		t.Fatalf("consent: %d", w.Code)
	}
	w, eval := h.call(http.MethodPost, "/api/evaluations", rec, map[string]any{
		"session_id": sid, "rubric_id": rubricID, "rubric_version": 1, "competency_ids": []string{"c1"},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("evaluation: %d %s", w.Code, w.Body.String())
	}
	evalID := eval["id"].(string)
	// Write scopes alone cannot read.
	for _, path := range []string{"/api/evaluations/" + evalID, "/api/agent-runs"} {
		if w, _ := h.callWith(http.MethodGet, path, "", writeKey.RawKey, nil); w.Code != http.StatusForbidden {
			t.Fatalf("write-only key GET %s = %d, want 403", path, w.Code)
		}
	}
	// A read key may read but not write.
	readKey, err := h.ident.CreateAPIKey(serverAdminCtx(), "read only", []string{"evaluations:read", "agent:read"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := h.callWith(http.MethodGet, "/api/evaluations/"+evalID, "", readKey.RawKey, nil); w.Code != http.StatusOK {
		t.Fatalf("read key GET evaluation = %d, want 200", w.Code)
	}
	if w, _ := h.callWith(http.MethodGet, "/api/agent-runs", "", readKey.RawKey, nil); w.Code != http.StatusOK {
		t.Fatalf("read key GET agent runs = %d, want 200", w.Code)
	}
	if w, _ := h.callWith(http.MethodPost, "/api/evaluations/"+evalID+"/submit", "", readKey.RawKey, map[string]any{}); w.Code != http.StatusForbidden {
		t.Fatalf("read key submit = %d, want 403", w.Code)
	}
	// An unknown route stays closed for any key.
	if w, _ := h.callWith(http.MethodGet, "/api/audit", "", readKey.RawKey, nil); w.Code != http.StatusForbidden {
		t.Fatalf("read key audit = %d, want 403", w.Code)
	}
}
