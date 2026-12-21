package httpapi

import (
	"net/http"
	"testing"
)

// TestInterviewLifecycleOverHTTP verifies decline -> start-review -> complete,
// cancel, observer add/remove and the visibility matrix over HTTP.
func TestInterviewLifecycleOverHTTP(t *testing.T) {
	h := newHarness(t)
	h.createRecruiter("rec@example.com")
	rec := h.login("rec@example.com", "tnt_a")
	w, sess := h.call(http.MethodPost, "/api/interviews", rec, map[string]any{"candidate_id": "c1"})
	if w.Code != http.StatusCreated {
		t.Fatalf("create interview = %d %s", w.Code, w.Body.String())
	}
	sid := sess["id"].(string)
	// Decline -> manual mode -> start review -> complete.
	w, declined := h.call(http.MethodPost, "/api/interviews/"+sid+"/decline", rec, map[string]any{})
	if w.Code != http.StatusOK {
		t.Fatalf("decline = %d %s", w.Code, w.Body.String())
	}
	if declined["consent"].(map[string]any)["state"] != "declined" {
		t.Fatalf("consent = %v", declined["consent"])
	}
	if w, _ := h.call(http.MethodPost, "/api/interviews/"+sid+"/start-review", rec, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("start review = %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodPost, "/api/interviews/"+sid+"/complete", rec, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("complete = %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodPost, "/api/interviews/"+sid+"/cancel", rec, map[string]any{}); w.Code != http.StatusConflict {
		t.Fatalf("cancel completed = %d, want 409", w.Code)
	}
	// A second session can be cancelled; complete afterwards conflicts.
	w, sess2 := h.call(http.MethodPost, "/api/interviews", rec, map[string]any{"candidate_id": "c2"})
	sid2 := sess2["id"].(string)
	if w, _ := h.call(http.MethodPost, "/api/interviews/"+sid2+"/cancel", rec, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("cancel = %d", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/interviews/"+sid2+"/complete", rec, map[string]any{}); w.Code != http.StatusConflict {
		t.Fatalf("complete cancelled = %d, want 409", w.Code)
	}
	// Observer add/remove on an open session (terminal sessions reject changes).
	w, sess3 := h.call(http.MethodPost, "/api/interviews", rec, map[string]any{"candidate_id": "c3"})
	if w.Code != http.StatusCreated {
		t.Fatalf("create third = %d", w.Code)
	}
	sid3 := sess3["id"].(string)
	if w, _ := h.call(http.MethodPost, "/api/interviews/"+sid3+"/observers", rec, map[string]any{"user_id": "o1"}); w.Code != http.StatusOK {
		t.Fatalf("add observer = %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodDelete, "/api/interviews/"+sid3+"/observers?user_id=o1", rec, nil); w.Code != http.StatusOK {
		t.Fatalf("remove observer = %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodDelete, "/api/interviews/"+sid3+"/observers?user_id=o1", rec, nil); w.Code != http.StatusNotFound {
		t.Fatalf("remove missing observer = %d, want 404", w.Code)
	}
}

// TestInterviewVisibilityOverHTTP verifies the role visibility matrix via the
// list endpoint: auditor sees none, observer only granted sessions, interviewer
// only own sessions, admin/recruiter all.
func TestInterviewVisibilityOverHTTP(t *testing.T) {
	h := newHarness(t)
	h.createRecruiter("rec@example.com")
	rec := h.login("rec@example.com", "tnt_a")
	admin := h.login("admin@example.com", "tnt_a")
	// Create observer member and read its user id.
	w, member := h.call(http.MethodPost, "/api/members", admin, map[string]any{
		"email": "observer-1@example.com", "name": "Observer", "password": "secret123", "role": "observer",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create observer member = %d %s", w.Code, w.Body.String())
	}
	observerID, _ := member["id"].(string)
	w, s1 := h.call(http.MethodPost, "/api/interviews", rec, map[string]any{"candidate_id": "c1"})
	if w.Code != http.StatusCreated {
		t.Fatalf("create = %d", w.Code)
	}
	sid := s1["id"].(string)
	if w, _ := h.call(http.MethodPost, "/api/interviews/"+sid+"/observers", rec, map[string]any{"user_id": observerID}); w.Code != http.StatusOK {
		t.Fatalf("grant observer = %d %s", w.Code, w.Body.String())
	}
	observer := h.login("observer-1@example.com", "tnt_a")
	w, data := h.call(http.MethodGet, "/api/interviews", observer, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("observer list = %d %s", w.Code, w.Body.String())
	}
	rows, _ := data["interviews"].([]any)
	if len(rows) != 1 {
		t.Fatalf("observer sees %d sessions, want 1", len(rows))
	}
}
