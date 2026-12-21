package httpapi

import (
	"net/http"
	"testing"
)

// setupReviewableSession creates an interviewer membership, a rubric, an
// interview conducted by that interviewer, consent, a transcript and a
// scorecard draft. It returns the interviewer's login token, the session id and
// the evaluation id.
func setupReviewableSession(t *testing.T, h *harness) (string, string, string) {
	t.Helper()
	h.createRecruiter("rec@example.com")
	rec := h.login("rec@example.com", "tnt_a")
	admin := h.login("admin@example.com", "tnt_a")
	h.createInterviewer("iv@example.com")

	// Find the interviewer's user id from the member list, then assign it as
	// the conductor of the session.
	w, members := h.call(http.MethodGet, "/api/members", admin, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list members: %d", w.Code)
	}
	var interviewerID string
	for _, raw := range members["members"].([]any) {
		m := raw.(map[string]any)
		if m["email"] == "iv@example.com" {
			interviewerID, _ = m["user_id"].(string)
			if interviewerID == "" {
				interviewerID, _ = m["id"].(string)
			}
		}
	}
	if interviewerID == "" {
		t.Fatalf("interviewer not found in members: %v", members)
	}
	rubricID := createTestRubric(t, h, rec)
	w, sess := h.call(http.MethodPost, "/api/interviews", rec, map[string]any{
		"candidate_id": "c1", "rubric_id": rubricID, "interviewer_id": interviewerID,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create interview: %d %s", w.Code, w.Body.String())
	}
	sid := sess["id"].(string)
	if w, _ := h.call(http.MethodPost, "/api/interviews/"+sid+"/consent", rec, map[string]any{
		"scopes": []string{"recording", "transcribe", "ai_evaluate"}, "text_version": "v1",
	}); w.Code != http.StatusOK {
		t.Fatalf("consent: %d", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/interviews/"+sid+"/transcript", rec, map[string]any{
		"provider": "mock",
		"segments": []map[string]any{{"speaker": "candidate", "text": "I built the payments platform", "start_ms": 0, "end_ms": 1000}},
	}); w.Code != http.StatusCreated {
		t.Fatalf("transcript: %d", w.Code)
	}
	w, eval := h.call(http.MethodPost, "/api/evaluations", rec, map[string]any{
		"session_id": sid, "rubric_id": rubricID, "rubric_version": 1, "competency_ids": []string{"c1"},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("evaluation: %d %s", w.Code, w.Body.String())
	}
	return h.login("iv@example.com", "tnt_a"), sid, eval["id"].(string)
}

// TestEvaluationReadAndReviewOverHTTP verifies the read model of a scorecard
// (AI evidence, human review, submission) and the role boundary: the conductor
// interviewer may read and review their own session, another interviewer cannot
// read it, auditors cannot read interview content, and a machine key needs the
// explicit evaluations:read scope.
func TestEvaluationReadAndReviewOverHTTP(t *testing.T) {
	h := newHarness(t)
	iv, _, evalID := setupReviewableSession(t, h)
	admin := h.login("admin@example.com", "tnt_a")

	// AI draft is attached by a recruiter/admin (interviewers do not trigger AI).
	if w, _ := h.call(http.MethodPost, "/api/evaluations/"+evalID+"/ai-draft", admin, map[string]any{
		"competency_id": "c1", "comment": "strong signal", "ai_score": 4,
		"items": []map[string]any{{"competency_id": "c1", "text": "I built the payments platform", "speaker": "candidate", "start_ms": 0, "end_ms": 1000, "source": "ai"}},
	}); w.Code != http.StatusOK {
		t.Fatalf("ai draft: %d %s", w.Code, w.Body.String())
	}
	// The conducting interviewer may read the scorecard, including the quote.
	w, got := h.call(http.MethodGet, "/api/evaluations/"+evalID, iv, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("interviewer get evaluation = %d %s", w.Code, w.Body.String())
	}
	if got["status"] != "draft" {
		t.Fatalf("status = %v", got["status"])
	}
	items, _ := got["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", items)
	}
	item := items[0].(map[string]any)
	aiItems, _ := item["ai_items"].([]any)
	if len(aiItems) != 1 || aiItems[0].(map[string]any)["text"] != "I built the payments platform" {
		t.Fatalf("ai evidence not exposed: %v", item["ai_items"])
	}
	if item["ai_score"] != float64(4) || item["ai_comment"] != "strong signal" {
		t.Fatalf("ai suggestion not exposed: %v", item)
	}
	// The conducting interviewer may review and submit.
	if w, rev := h.call(http.MethodPost, "/api/evaluations/"+evalID+"/review", iv, map[string]any{
		"competency_id": "c1", "score": 5, "comment": "verified",
	}); w.Code != http.StatusOK {
		t.Fatalf("interviewer review = %d %s", w.Code, w.Body.String())
	} else if len(rev["items"].([]any)) != 1 {
		t.Fatalf("review response = %v", rev)
	}
	if w, _ := h.call(http.MethodPost, "/api/evaluations/"+evalID+"/submit", iv, map[string]any{"summary": "strong"}); w.Code != http.StatusOK {
		t.Fatalf("interviewer submit = %d %s", w.Code, w.Body.String())
	}
	// Read back the human review: reviewer id, comments and timestamps.
	w, got = h.call(http.MethodGet, "/api/evaluations/"+evalID, iv, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get after submit = %d", w.Code)
	}
	item = got["items"].([]any)[0].(map[string]any)
	if item["score"] != float64(5) || item["reviewed"] != true || item["reviewed_by"] == "" || item["human_comment"] != "verified" {
		t.Fatalf("review not exposed: %v", item)
	}
	if got["status"] != "submitted" || got["summary"] != "strong" || got["submitted_by"] == "" {
		t.Fatalf("submission not exposed: %v", got)
	}

	// Another interviewer cannot read this session's scorecard.
	h.createInterviewer("iv2@example.com")
	iv2 := h.login("iv2@example.com", "tnt_a")
	if w, _ := h.call(http.MethodGet, "/api/evaluations/"+evalID, iv2, nil); w.Code != http.StatusForbidden {
		t.Fatalf("other interviewer get = %d, want 403", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/evaluations/"+evalID+"/review", iv2, map[string]any{
		"competency_id": "c1", "score": 1,
	}); w.Code != http.StatusForbidden {
		t.Fatalf("other interviewer review = %d, want 403", w.Code)
	}

	// An auditor never reads interview content.
	h.createAuditor("audito@example.com")
	auditor := h.login("audito@example.com", "tnt_a")
	if w, _ := h.call(http.MethodGet, "/api/evaluations/"+evalID, auditor, nil); w.Code != http.StatusForbidden {
		t.Fatalf("auditor get = %d, want 403", w.Code)
	}

	// An observer sees only sessions they were invited to.
	h.createObserver("obs@example.com")
	obs := h.login("obs@example.com", "tnt_a")
	if w, _ := h.call(http.MethodGet, "/api/evaluations/"+evalID, obs, nil); w.Code != http.StatusForbidden {
		t.Fatalf("uninvited observer get = %d, want 403", w.Code)
	}
	rec := h.login("rec@example.com", "tnt_a")
	// Resolve the observer's user id and grant per-session access.
	_, members := h.call(http.MethodGet, "/api/members", h.login("admin@example.com", "tnt_a"), nil)
	var obsID string
	for _, raw := range members["members"].([]any) {
		m := raw.(map[string]any)
		if m["email"] == "obs@example.com" {
			obsID, _ = m["user_id"].(string)
			if obsID == "" {
				obsID, _ = m["id"].(string)
			}
		}
	}
	// Find the session id via the evaluation's session_id.
	_, got = h.call(http.MethodGet, "/api/evaluations/"+evalID, admin, nil)
	sid, _ := got["session_id"].(string)
	if w, _ := h.call(http.MethodPost, "/api/interviews/"+sid+"/observers", rec, map[string]any{"user_id": obsID}); w.Code != http.StatusOK {
		t.Fatalf("grant observer = %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodGet, "/api/evaluations/"+evalID, obs, nil); w.Code != http.StatusOK {
		t.Fatalf("invited observer get = %d, want 200", w.Code)
	}

	// A machine key needs evaluations:read; evaluations:write alone cannot read.
	readKey, err := h.ident.CreateAPIKey(serverAdminCtx(), "read evals", []string{"evaluations:read"}, 3600*1e9)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := h.callWith(http.MethodGet, "/api/evaluations/"+evalID, "", readKey.RawKey, nil); w.Code != http.StatusOK {
		t.Fatalf("machine read with scope = %d, want 200", w.Code)
	}
	writeKey, err := h.ident.CreateAPIKey(serverAdminCtx(), "write evals", []string{"evaluations:write"}, 3600*1e9)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := h.callWith(http.MethodGet, "/api/evaluations/"+evalID, "", writeKey.RawKey, nil); w.Code != http.StatusForbidden {
		t.Fatalf("machine read without scope = %d, want 403", w.Code)
	}
}

// TestAgentRunsReadOverHTTP verifies the run read model (GET list and detail)
// and its access rules: admins/recruiters/auditors may read, interviewers and
// observers may not, and machine keys need agent:read.
func TestAgentRunsReadOverHTTP(t *testing.T) {
	h := newHarness(t)
	admin := h.login("admin@example.com", "tnt_a")
	w, run := h.call(http.MethodPost, "/api/agent-runs", admin, map[string]any{
		"kind": "screening_agent", "input_ref": "application:app_1", "needs_approval": true,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("start run: %d %s", w.Code, w.Body.String())
	}
	runID, _ := run["id"].(string)
	// Complete the run so the read model carries output and usage.
	if w, _ := h.call(http.MethodPost, "/api/agent-runs/"+runID+"/complete", admin, map[string]any{
		"provider": "mock", "model": "m", "output_json": `{"summary":"draft"}`, "prompt_tokens": 5, "completion_tokens": 7,
	}); w.Code != http.StatusOK {
		t.Fatalf("complete run: %d %s", w.Code, w.Body.String())
	}
	w, data := h.call(http.MethodGet, "/api/agent-runs", admin, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list runs = %d %s", w.Code, w.Body.String())
	}
	if runs, _ := data["runs"].([]any); len(runs) != 1 {
		t.Fatalf("runs = %v", data["runs"])
	}
	w, detail := h.call(http.MethodGet, "/api/agent-runs/"+runID, admin, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get run = %d %s", w.Code, w.Body.String())
	}
	if detail["status"] != "completed" || detail["output_json"] != `{"summary":"draft"}` || detail["model"] != "m" || detail["provider"] != "mock" {
		t.Fatalf("run detail = %v", detail)
	}
	if detail["prompt_tokens"] != float64(5) || detail["completion_tokens"] != float64(7) || detail["created_by"] == "" {
		t.Fatalf("usage/creator missing: %v", detail)
	}
	// Admin cannot approve their own run; another human may. The detail exposes
	// the approval record.
	h.createRecruiter("rec@example.com")
	rec := h.login("rec@example.com", "tnt_a")
	if w, _ := h.call(http.MethodPost, "/api/agent-runs/"+runID+"/approve", rec, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("approve = %d %s", w.Code, w.Body.String())
	}
	_, detail = h.call(http.MethodGet, "/api/agent-runs/"+runID, admin, nil)
	if detail["status"] != "approved" || detail["approved_by"] == "" || detail["decision_at"] == nil {
		t.Fatalf("approval record missing: %v", detail)
	}
	// Auditor may read runs; interviewer and observer may not.
	h.createAuditor("audito@example.com")
	auditor := h.login("audito@example.com", "tnt_a")
	if w, _ := h.call(http.MethodGet, "/api/agent-runs", auditor, nil); w.Code != http.StatusOK {
		t.Fatalf("auditor list runs = %d, want 200", w.Code)
	}
	h.createInterviewer("iv@example.com")
	iv := h.login("iv@example.com", "tnt_a")
	if w, _ := h.call(http.MethodGet, "/api/agent-runs", iv, nil); w.Code != http.StatusForbidden {
		t.Fatalf("interviewer list runs = %d, want 403", w.Code)
	}
	h.createObserver("obs@example.com")
	obs := h.login("obs@example.com", "tnt_a")
	if w, _ := h.call(http.MethodGet, "/api/agent-runs/"+runID, obs, nil); w.Code != http.StatusForbidden {
		t.Fatalf("observer get run = %d, want 403", w.Code)
	}
	// A machine key needs agent:read.
	readKey, err := h.ident.CreateAPIKey(serverAdminCtx(), "read runs", []string{"agent:read"}, 3600*1e9)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := h.callWith(http.MethodGet, "/api/agent-runs", "", readKey.RawKey, nil); w.Code != http.StatusOK {
		t.Fatalf("machine list runs with scope = %d, want 200", w.Code)
	}
	writeKey, err := h.ident.CreateAPIKey(serverAdminCtx(), "write runs", []string{"agent:write"}, 3600*1e9)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := h.callWith(http.MethodGet, "/api/agent-runs/"+runID, "", writeKey.RawKey, nil); w.Code != http.StatusForbidden {
		t.Fatalf("machine get run without scope = %d, want 403", w.Code)
	}
	// Unknown run is 404.
	if w, _ := h.call(http.MethodGet, "/api/agent-runs/run_missing", admin, nil); w.Code != http.StatusNotFound {
		t.Fatalf("missing run = %d, want 404", w.Code)
	}
}
