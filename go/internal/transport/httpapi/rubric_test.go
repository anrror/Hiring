package httpapi

import (
	"net/http"
	"testing"
)

// TestRubricOverHTTP verifies rubric creation, versioning, the scorecard
// pinning rule (only competencies of the pinned version are accepted) and the
// RBAC for rubric administration.
func TestRubricOverHTTP(t *testing.T) {
	h := newHarness(t)
	h.createRecruiter("rec@example.com")
	admin := h.login("admin@example.com", "tnt_a")
	rec := h.login("rec@example.com", "tnt_a")
	anchors := map[string]string{"1": "poor", "2": "weak", "3": "ok", "4": "good", "5": "excellent"}
	w, created := h.call(http.MethodPost, "/api/rubrics", rec, map[string]any{
		"name": "Backend rubric", "description": "d",
		"competencies": []map[string]any{{"id": "c1", "name": "Coding", "anchors": anchors}},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create rubric: %d %s", w.Code, w.Body.String())
	}
	rubricID := created["id"].(string)
	if created["current_version"] != float64(1) {
		t.Fatalf("current_version = %v", created["current_version"])
	}
	// List and get.
	w, list := h.call(http.MethodGet, "/api/rubrics", rec, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list rubrics: %d", w.Code)
	}
	rubrics, _ := list["rubrics"].([]any)
	if len(rubrics) != 1 {
		t.Fatalf("rubrics = %d", len(rubrics))
	}
	if w, _ := h.call(http.MethodGet, "/api/rubrics/"+rubricID, rec, nil); w.Code != http.StatusOK {
		t.Fatalf("get rubric: %d", w.Code)
	}
	// A new immutable version adds competency c2.
	anchors2 := map[string]string{"1": "a", "2": "b", "3": "c", "4": "d", "5": "e"}
	w, v2 := h.call(http.MethodPost, "/api/rubrics/"+rubricID+"/versions", rec, map[string]any{
		"competencies": []map[string]any{
			{"id": "c1", "name": "Coding", "anchors": anchors},
			{"id": "c2", "name": "System design", "anchors": anchors2},
		},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("add version: %d %s", w.Code, w.Body.String())
	}
	if v2["version"] != float64(2) {
		t.Fatalf("version = %v", v2["version"])
	}
	// Version 1 is unchanged (still one competency).
	w, v1 := h.call(http.MethodGet, "/api/rubrics/"+rubricID, rec, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get rubric after version: %d", w.Code)
	}
	versions, _ := v1["versions"].([]any)
	if len(versions) != 2 {
		t.Fatalf("versions = %d", len(versions))
	}
	first := versions[0].(map[string]any)
	if comps, _ := first["competencies"].([]any); len(comps) != 1 {
		t.Fatalf("version 1 changed: %v", first["competencies"])
	}
	// An interview + evaluation pinned to version 1 rejects c2.
	interviewer := h.login("admin@example.com", "tnt_a")
	_ = interviewer
	w, sess := h.call(http.MethodPost, "/api/interviews", rec, map[string]any{"candidate_id": "cand_1", "rubric_id": rubricID})
	if w.Code != http.StatusCreated {
		t.Fatalf("interview: %d", w.Code)
	}
	sid := sess["id"].(string)
	if w, _ := h.call(http.MethodPost, "/api/interviews/"+sid+"/consent", rec, map[string]any{
		"scopes": []string{"recording", "transcribe", "ai_evaluate"}, "text_version": "v1",
	}); w.Code != http.StatusOK {
		t.Fatalf("consent: %d", w.Code)
	}
	// c2 is not part of version 1 -> 400.
	if w, _ := h.call(http.MethodPost, "/api/evaluations", rec, map[string]any{
		"session_id": sid, "rubric_id": rubricID, "rubric_version": 1, "competency_ids": []string{"c1", "c2"},
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("competency outside pinned version = %d, want 400", w.Code)
	}
	// c1 alone works for version 1; version 2 accepts c2 on a fresh session
	// (a session has exactly one scorecard).
	if w, _ := h.call(http.MethodPost, "/api/evaluations", rec, map[string]any{
		"session_id": sid, "rubric_id": rubricID, "rubric_version": 1, "competency_ids": []string{"c1"},
	}); w.Code != http.StatusCreated {
		t.Fatalf("pinned version c1 = %d", w.Code)
	}
	// A second scorecard for the same session is refused with the Node code.
	if w, body := h.call(http.MethodPost, "/api/evaluations", rec, map[string]any{
		"session_id": sid, "rubric_id": rubricID, "rubric_version": 2, "competency_ids": []string{"c1", "c2"},
	}); w.Code != http.StatusConflict {
		t.Fatalf("second scorecard = %d, want 409", w.Code)
	} else if errObj, _ := body["error"].(map[string]any); errObj["code"] != "EVALUATION_EXISTS" {
		t.Fatalf("second scorecard code = %v", errObj["code"])
	}
	w, sess2 := h.call(http.MethodPost, "/api/interviews", rec, map[string]any{"candidate_id": "cand_2", "rubric_id": rubricID})
	if w.Code != http.StatusCreated {
		t.Fatalf("second interview: %d", w.Code)
	}
	sid2 := sess2["id"].(string)
	if w, _ := h.call(http.MethodPost, "/api/interviews/"+sid2+"/consent", rec, map[string]any{
		"scopes": []string{"recording", "transcribe", "ai_evaluate"}, "text_version": "v1",
	}); w.Code != http.StatusOK {
		t.Fatalf("second consent: %d", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/evaluations", rec, map[string]any{
		"session_id": sid2, "rubric_id": rubricID, "rubric_version": 2, "competency_ids": []string{"c1", "c2"},
	}); w.Code != http.StatusCreated {
		t.Fatalf("version 2 c1+c2 = %d", w.Code)
	}
	// Unknown rubric or version is rejected.
	if w, _ := h.call(http.MethodPost, "/api/evaluations", rec, map[string]any{
		"session_id": sid, "rubric_id": "rub_missing", "rubric_version": 1, "competency_ids": []string{"c1"},
	}); w.Code != http.StatusNotFound {
		t.Fatalf("missing rubric = %d, want 404", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/evaluations", rec, map[string]any{
		"session_id": sid, "rubric_id": rubricID, "rubric_version": 9, "competency_ids": []string{"c1"},
	}); w.Code != http.StatusNotFound {
		t.Fatalf("missing version = %d, want 404", w.Code)
	}
	// Interviewer cannot create rubrics; admin can. Machine keys have no access.
	h.createInterviewer("iv@example.com")
	iv := h.login("iv@example.com", "tnt_a")
	if w, _ := h.call(http.MethodPost, "/api/rubrics", iv, map[string]any{
		"name": "X", "competencies": []map[string]any{{"id": "c1", "name": "C", "anchors": anchors}},
	}); w.Code != http.StatusForbidden {
		t.Fatalf("interviewer create rubric = %d, want 403", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/rubrics", admin, map[string]any{
		"name": "Admin rubric", "competencies": []map[string]any{{"id": "c1", "name": "C", "anchors": anchors}},
	}); w.Code != http.StatusCreated {
		t.Fatalf("admin create rubric = %d", w.Code)
	}
	// An invalid rubric (missing anchors) is rejected.
	if w, _ := h.call(http.MethodPost, "/api/rubrics", rec, map[string]any{
		"name": "Bad", "competencies": []map[string]any{{"id": "c1", "name": "C"}},
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid rubric = %d, want 400", w.Code)
	}
	// Machine API key cannot reach rubrics at all (fail-closed scope map).
	key, err := h.ident.CreateAPIKey(serverAdminCtx(), "read", []string{"jobs:read"}, 3600*1e9)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := h.callWith(http.MethodGet, "/api/rubrics", "", key.RawKey, nil); w.Code != http.StatusForbidden {
		t.Fatalf("machine list rubrics = %d, want 403", w.Code)
	}
}
