package httpapi

import (
	"net/http"
	"testing"
)

// jobWithId posts and publishes a job, returning its id.
func jobWithId(t *testing.T, h *harness, rec, admin string) string {
	t.Helper()
	w, job := h.call(http.MethodPost, "/api/jobs", rec, map[string]any{
		"title": "Lifecycle Job", "headcount": 1, "jd": "JD", "rubric_id": "rub_1",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create job: %d %s", w.Code, w.Body.String())
	}
	id := job["id"].(string)
	if w, _ := h.call(http.MethodPost, "/api/jobs/"+id+"/submit", rec, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("submit: %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodPost, "/api/jobs/"+id+"/approve", admin, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodPost, "/api/jobs/"+id+"/publish", rec, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("publish: %d %s", w.Code, w.Body.String())
	}
	return id
}

func TestJobLifecycleOverHTTP(t *testing.T) {
	h := newHarness(t)
	h.createRecruiter("recruiter@example.com")
	admin := h.login("admin@example.com", "tnt_a")
	rec := h.login("recruiter@example.com", "tnt_a")
	id := jobWithId(t, h, rec, admin)

	// Pause, then applications are refused with 409.
	if w, _ := h.call(http.MethodPost, "/api/jobs/"+id+"/pause", rec, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("pause = %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodPost, "/api/applications", rec, map[string]any{
		"job_id": id, "candidate_name": "Blocked", "source": "careers",
	}); w.Code != http.StatusConflict {
		t.Fatalf("apply while paused = %d, want 409", w.Code)
	}
	// Resume allows applications again.
	if w, _ := h.call(http.MethodPost, "/api/jobs/"+id+"/resume", rec, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("resume = %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodPost, "/api/applications", rec, map[string]any{
		"job_id": id, "candidate_name": "Allowed", "source": "careers",
	}); w.Code != http.StatusCreated {
		t.Fatalf("apply after resume = %d %s", w.Code, w.Body.String())
	}
	// Close is terminal.
	if w, _ := h.call(http.MethodPost, "/api/jobs/"+id+"/close", rec, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("close = %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodPost, "/api/jobs/"+id+"/resume", rec, map[string]any{}); w.Code != http.StatusConflict {
		t.Fatalf("resume closed = %d, want 409", w.Code)
	}
	// Interviewer cannot pause/resume/close.
	h.createInterviewer("interviewer@example.com")
	h2 := newHarness(t)
	h2.createRecruiter("r@example.com")
	h2.createInterviewer("i@example.com")
	admin2 := h2.login("admin@example.com", "tnt_a")
	rec2 := h2.login("r@example.com", "tnt_a")
	iv := h2.login("i@example.com", "tnt_a")
	id2 := jobWithId(t, h2, rec2, admin2)
	if w, _ := h2.call(http.MethodPost, "/api/jobs/"+id2+"/pause", iv, map[string]any{}); w.Code != http.StatusForbidden {
		t.Fatalf("interviewer pause = %d, want 403", w.Code)
	}
}

func TestOfferWithdrawAndUpdateOverHTTP(t *testing.T) {
	h := newHarness(t)
	h.createRecruiter("recruiter@example.com")
	admin := h.login("admin@example.com", "tnt_a")
	rec := h.login("recruiter@example.com", "tnt_a")
	jobID := jobWithId(t, h, rec, admin)
	w, app := h.call(http.MethodPost, "/api/applications", rec, map[string]any{
		"job_id": jobID, "candidate_name": "Offer Candidate", "source": "careers",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create app: %d %s", w.Code, w.Body.String())
	}
	appID := app["id"].(string)
	for _, stage := range []string{"screening", "interview", "offer"} {
		if w, _ := h.call(http.MethodPost, "/api/applications/"+appID+"/move", rec, map[string]any{"stage": stage}); w.Code != http.StatusOK {
			t.Fatalf("move %s: %d", stage, w.Code)
		}
	}
	w, offer := h.call(http.MethodPost, "/api/offers", rec, map[string]any{
		"application_id": appID, "base_salary_fen": 5000000, "bonus_months": 1,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create offer: %d %s", w.Code, w.Body.String())
	}
	offerID := offer["id"].(string)
	// Update a draft offer over HTTP.
	if w, _ := h.call(http.MethodPost, "/api/offers/"+offerID+"/update", rec, map[string]any{
		"base_salary_fen": 6000000, "bonus_months": 2, "start_date": "2026-01-01",
	}); w.Code != http.StatusOK {
		t.Fatalf("update draft = %d %s", w.Code, w.Body.String())
	}
	// Withdraw the draft.
	if w, _ := h.call(http.MethodPost, "/api/offers/"+offerID+"/withdraw", rec, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("withdraw = %d %s", w.Code, w.Body.String())
	}
	// A withdrawn offer cannot be accepted.
	if w, _ := h.call(http.MethodPost, "/api/offers/"+offerID+"/accept", rec, map[string]any{}); w.Code != http.StatusConflict {
		t.Fatalf("accept withdrawn = %d, want 409", w.Code)
	}
	// Updating a withdrawn offer is rejected.
	if w, _ := h.call(http.MethodPost, "/api/offers/"+offerID+"/update", rec, map[string]any{
		"base_salary_fen": 7000000,
	}); w.Code != http.StatusConflict {
		t.Fatalf("update withdrawn = %d, want 409", w.Code)
	}
}
