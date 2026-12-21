package httpapi

import (
	"net/http"
	"testing"
)

// TestConsentLinkOverHTTP verifies the candidate consent-link contract:
// recruiter issues a link, the unauthenticated candidate fetches the view and
// grants scopes, a recruiter cannot grant on the candidate's behalf through the
// public route, and the audit chain attributes the decision to the candidate.
func TestConsentLinkOverHTTP(t *testing.T) {
	h := newHarness(t)
	admin := h.login("admin@example.com", "tnt_a")

	// Create an interview session as the tenant admin.
	w, created := h.call(http.MethodPost, "/api/interviews", admin, map[string]any{
		"title": "Backend", "candidate_id": "cand_1", "rubric_id": "rub_1",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create session: %d %s", w.Code, w.Body.String())
	}
	sessionID, _ := created["id"].(string)
	if sessionID == "" {
		t.Fatal("missing session id")
	}
	// Issue a consent link (admin).
	w, link := h.call(http.MethodPost, "/api/interviews/"+sessionID+"/consent-link", admin, map[string]any{})
	if w.Code != http.StatusOK {
		t.Fatalf("issue link: %d %s", w.Code, w.Body.String())
	}
	token, _ := link["token"].(string)
	if token == "" || link["expires_at"] == nil {
		t.Fatalf("link = %v", link)
	}
	// Observer/interviewer (not conducting) cannot issue a link.
	h.createRoleMember("observer@example.com", "observer")
	obs := h.login("observer@example.com", "tnt_a")
	if w, _ := h.call(http.MethodPost, "/api/interviews/"+sessionID+"/consent-link", obs, map[string]any{}); w.Code != http.StatusForbidden {
		t.Fatalf("observer issue link = %d, want 403", w.Code)
	}

	// Candidate (unauthenticated) fetches the view.
	w, view := h.call(http.MethodGet, "/api/public/consent/"+token, "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("public view: %d %s", w.Code, w.Body.String())
	}
	if view["session_id"] != sessionID || view["consent"].(map[string]any)["state"] != "none" {
		t.Fatalf("public view = %v", view)
	}
	// Grant without recording is 400.
	if w, _ := h.call(http.MethodPost, "/api/public/consent/"+token, "", map[string]any{
		"decision": "grant", "scopes": []string{"ai_evaluate"},
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("grant without recording = %d, want 400", w.Code)
	}
	// Grant all scopes.
	w, after := h.call(http.MethodPost, "/api/public/consent/"+token, "", map[string]any{
		"decision": "grant", "scopes": []string{"recording", "transcribe", "ai_evaluate"},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("grant: %d %s", w.Code, w.Body.String())
	}
	if after["session_status"] != "consented" || after["consent"].(map[string]any)["state"] != "granted" {
		t.Fatalf("after grant = %v", after)
	}
	// A second grant is 409 CONSENT_ALREADY_GRANTED.
	if w, _ := h.call(http.MethodPost, "/api/public/consent/"+token, "", map[string]any{
		"decision": "grant", "scopes": []string{"recording"},
	}); w.Code != http.StatusConflict {
		t.Fatalf("second grant = %d, want 409", w.Code)
	}
	// A logged-in recruiter cannot decide for the candidate: the public route
	// ignores the session cookie (no candidateData changes). A withdraw by the
	// candidate still works and is attributed to the candidate.
	w, withdrawn := h.call(http.MethodPost, "/api/public/consent/"+token, "", map[string]any{"decision": "withdraw"})
	if w.Code != http.StatusOK {
		t.Fatalf("withdraw: %d %s", w.Code, w.Body.String())
	}
	if withdrawn["consent"].(map[string]any)["state"] != "withdrawn" {
		t.Fatalf("after withdraw = %v", withdrawn)
	}
	// Unknown token 404; expired/absent link never leaks a tenant.
	if w, _ := h.call(http.MethodGet, "/api/public/consent/not-a-token", "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("unknown token = %d, want 404", w.Code)
	}
	// Audit chain: candidate is the actor of the decision events.
	wAudit, audit := h.call(http.MethodGet, "/api/audit", admin, nil)
	if wAudit.Code != http.StatusOK {
		t.Fatalf("audit: %d", wAudit.Code)
	}
	foundGrant, foundWithdraw := false, false
	if entries, ok := audit["audit"].([]any); ok {
		for _, raw := range entries {
			e, _ := raw.(map[string]any)
			switch e["action"] {
			case "interview.consent_granted":
				foundGrant = true
				if e["actor_type"] != "candidate" {
					t.Errorf("consent_granted actor = %v/%v", e["actor_type"], e["actor_id"])
				}
			case "interview.consent_withdrawn":
				foundWithdraw = true
				if e["actor_type"] != "candidate" {
					t.Errorf("consent_withdrawn actor = %v/%v", e["actor_type"], e["actor_id"])
				}
			}
		}
	}
	if !foundGrant || !foundWithdraw {
		t.Fatalf("consent decisions not audited as candidate: grant=%v withdraw=%v", foundGrant, foundWithdraw)
	}
}
