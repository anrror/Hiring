package httpapi

import (
	"net/http"
	"testing"
)

// TestTranscriptOverHTTP verifies the transcript endpoints and that an AI
// evidence draft is verified against the stored transcript, not a caller text.
func TestTranscriptOverHTTP(t *testing.T) {
	h := newHarness(t)
	rec := h.login("admin@example.com", "tnt_a") // admin may create/grant
	rubricID := createTestRubric(t, h, rec)
	w, sess := h.call(http.MethodPost, "/api/interviews", rec, map[string]any{"candidate_id": "c1", "rubric_id": rubricID})
	if w.Code != http.StatusCreated {
		t.Fatalf("create interview: %d", w.Code)
	}
	sid := sess["id"].(string)
	if w, _ := h.call(http.MethodPost, "/api/interviews/"+sid+"/consent", rec, map[string]any{
		"scopes": []string{"recording", "transcribe", "ai_evaluate"}, "text_version": "v1",
	}); w.Code != http.StatusOK {
		t.Fatalf("consent: %d", w.Code)
	}
	// No transcript yet: the endpoint is 404 and an AI draft cannot be attached.
	if w, _ := h.call(http.MethodGet, "/api/interviews/"+sid+"/transcript", rec, nil); w.Code != http.StatusNotFound {
		t.Fatalf("no transcript get = %d, want 404", w.Code)
	}
	// Add a transcript.
	w, tr := h.call(http.MethodPost, "/api/interviews/"+sid+"/transcript", rec, map[string]any{
		"provider": "mock",
		"segments": []map[string]any{{"speaker": "candidate", "text": "I built the payments platform", "start_ms": 0, "end_ms": 1000}},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("add transcript = %d %s", w.Code, w.Body.String())
	}
	if tr["version"] != float64(1) {
		t.Fatalf("version = %v", tr["version"])
	}
	if w, _ := h.call(http.MethodGet, "/api/interviews/"+sid+"/transcript", rec, nil); w.Code != http.StatusOK {
		t.Fatalf("get transcript = %d", w.Code)
	}
	// Evaluation + AI draft: quote not in stored transcript is rejected even with
	// a transcript_text field; a matching quote is accepted without it.
	w, eval := h.call(http.MethodPost, "/api/evaluations", rec, map[string]any{
		"session_id": sid, "rubric_id": rubricID, "rubric_version": 1, "competency_ids": []string{"c1"},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create eval: %d %s", w.Code, w.Body.String())
	}
	evalID := eval["id"].(string)
	item := func(text string) []map[string]any {
		return []map[string]any{{"competency_id": "c1", "text": text, "speaker": "candidate", "source": "ai"}}
	}
	if w, _ := h.call(http.MethodPost, "/api/evaluations/"+evalID+"/ai-draft", rec, map[string]any{
		"competency_id": "c1", "comment": "x", "ai_score": 4,
		"items": item("I led the whole company"), "transcript_text": "I led the whole company",
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("fake transcript quote = %d, want 400", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/evaluations/"+evalID+"/ai-draft", rec, map[string]any{
		"competency_id": "c1", "comment": "strong", "ai_score": 4,
		"items": item("I built the payments platform"),
	}); w.Code != http.StatusOK {
		t.Fatalf("stored transcript quote = %d %s", w.Code, w.Body.String())
	}
	// A new transcript version becomes the source of truth.
	if w, _ := h.call(http.MethodPost, "/api/interviews/"+sid+"/transcript", rec, map[string]any{
		"provider": "mock",
		"segments": []map[string]any{{"speaker": "candidate", "text": "I built the search platform", "start_ms": 0, "end_ms": 1000}},
	}); w.Code != http.StatusCreated {
		t.Fatalf("add second transcript = %d", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/evaluations/"+evalID+"/ai-draft", rec, map[string]any{
		"competency_id": "c1", "comment": "x", "ai_score": 4,
		"items": item("I built the payments platform"),
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("old version quote = %d, want 400", w.Code)
	}
	// Withdrawing consent removes the transcripts (404 afterwards).
	if w, _ := h.call(http.MethodPost, "/api/interviews/"+sid+"/withdraw", rec, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("withdraw = %d", w.Code)
	}
	if w, _ := h.call(http.MethodGet, "/api/interviews/"+sid+"/transcript", rec, nil); w.Code != http.StatusNotFound {
		t.Fatalf("transcript after withdraw = %d, want 404", w.Code)
	}
}
