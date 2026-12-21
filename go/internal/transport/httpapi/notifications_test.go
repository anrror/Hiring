package httpapi

import (
	"net/http"
	"testing"
)

// TestNotificationsAndInterviewInviteOverHTTP covers the local outbox and the
// cross-context invite: recruiter invites an application -> 201 with a session,
// a candidate consent link and a queued notification; the link resolves through
// the public consent endpoint; list shows the notification; a human marks it
// sent; an interviewer cannot read it; an observer cannot invite.
func TestNotificationsAndInterviewInviteOverHTTP(t *testing.T) {
	h := newHarness(t)
	h.srv = h.srv.WithPublicBaseURL("https://careers.example")
	admin := h.login("admin@example.com", "tnt_a")
	rubricID := createTestRubric(t, h, admin)
	rec := h.login("admin@example.com", "tnt_a")

	// Job bound to the rubric + an application with a candidate email.
	w, job := h.call(http.MethodPost, "/api/jobs", rec, map[string]any{
		"title": "Backend Engineer", "headcount": 1, "jd": "JD", "rubric_id": rubricID,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create job: %d %s", w.Code, w.Body.String())
	}
	jobID, _ := job["id"].(string)
	w, app := h.call(http.MethodPost, "/api/applications", rec, map[string]any{
		"job_id": jobID, "candidate_name": "李雷", "candidate_email": "lilei@example.com",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create application: %d %s", w.Code, w.Body.String())
	}
	appID, _ := app["id"].(string)

	// Invite through the cross-context orchestration.
	w, invite := h.call(http.MethodPost, "/api/applications/"+appID+"/interview-invite", rec, map[string]any{})
	if w.Code != http.StatusCreated {
		t.Fatalf("invite: %d %s", w.Code, w.Body.String())
	}
	sessionID, _ := invite["session_id"].(string)
	link, _ := invite["candidate_link"].(string)
	if sessionID == "" || link == "" || !hasPrefix(link, "https://careers.example/consent/") {
		t.Fatalf("invite = %v", invite)
	}
	notif, _ := invite["notification"].(map[string]any)
	if notif == nil || notif["status"] != "queued" || notif["template"] != "interview_consent_link" ||
		notif["ref_type"] != "session" || notif["ref_id"] != sessionID {
		t.Fatalf("notification = %v", notif)
	}
	if notif["to_email"] != "lilei@example.com" {
		t.Fatalf("to_email = %v", notif["to_email"])
	}
	notifID, _ := notif["id"].(string)

	// The invitation's consent link is the candidate's real link: the public
	// consent view resolves it and shows the created session.
	token := link[len("https://careers.example/consent/"):]
	w, view := h.call(http.MethodGet, "/api/public/consent/"+token, "", nil)
	if w.Code != http.StatusOK || view["session_id"] != sessionID {
		t.Fatalf("public consent view: %d %v", w.Code, view)
	}

	// List and mark-sent through the outbox API.
	w, list := h.call(http.MethodGet, "/api/notifications", rec, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	found := false
	for _, raw := range list["notifications"].([]any) {
		if row, ok := raw.(map[string]any); ok && row["id"] == notifID {
			found = true
		}
	}
	if !found {
		t.Fatalf("notification missing from list: %v", list)
	}
	w, sent := h.call(http.MethodPost, "/api/notifications/"+notifID+"/sent", rec, map[string]any{})
	if w.Code != http.StatusOK || sent["status"] != "sent" {
		t.Fatalf("mark sent: %d %v", w.Code, sent)
	}
	// Single-notification read; an unknown id is 404 and another tenant's id
	// is indistinguishable from a missing one.
	if w, got := h.call(http.MethodGet, "/api/notifications/"+notifID, rec, nil); w.Code != http.StatusOK || got["id"] != notifID {
		t.Fatalf("get notification: %d %v", w.Code, got)
	}
	if w, _ := h.call(http.MethodGet, "/api/notifications/ntf_missing", rec, nil); w.Code != http.StatusNotFound {
		t.Fatalf("missing notification = %d, want 404", w.Code)
	}

	// Queue a manual notification and validate the API shape.
	w, manual := h.call(http.MethodPost, "/api/notifications", rec, map[string]any{
		"template": "reminder", "to_email": "cand@example.com", "subject": "提醒", "body": "明天面试", "ref_type": "session", "ref_id": sessionID,
	})
	if w.Code != http.StatusCreated || manual["status"] != "queued" || manual["template"] != "reminder" {
		t.Fatalf("manual queue: %d %v", w.Code, manual)
	}
	// Invalid: an unknown-only scope-like field is fine, but an empty subject
	// falls back to a default; a malformed recipient email is 400.
	if w, _ := h.call(http.MethodPost, "/api/notifications", rec, map[string]any{"to_email": "not-an-email", "subject": "s"}); w.Code != http.StatusBadRequest {
		t.Fatalf("bad email = %d, want 400", w.Code)
	}

	// The audit chain records the queued and sent actions under the
	// notification entity, without copying the message body (PII-safe).
	w, audit := h.call(http.MethodGet, "/api/audit", rec, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("audit: %d", w.Code)
	}
	queuedAudited, sentAudited := false, false
	if entries, ok := audit["audit"].([]any); ok {
		for _, raw := range entries {
			e, _ := raw.(map[string]any)
			if e["entity_type"] != "notification" || e["entity_id"] != notifID {
				continue
			}
			switch e["action"] {
			case "notification.queued":
				queuedAudited = true
			case "notification.sent":
				sentAudited = true
			}
			if meta, ok := e["metadata"].(map[string]any); ok {
				if _, hasBody := meta["body"]; hasBody {
					t.Fatalf("audit metadata contains message body: %v", meta)
				}
			}
		}
	}
	if !queuedAudited || !sentAudited {
		t.Fatalf("notification audit: queued=%v sent=%v", queuedAudited, sentAudited)
	}

	// An interviewer (tenant member) cannot read the outbox (403).
	h.createRoleMember("interviewer@example.com", "interviewer")
	iv := h.login("interviewer@example.com", "tnt_a")
	if w, _ := h.call(http.MethodGet, "/api/notifications", iv, nil); w.Code != http.StatusForbidden {
		t.Fatalf("interviewer list = %d, want 403", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/notifications", iv, map[string]any{"subject": "s"}); w.Code != http.StatusForbidden {
		t.Fatalf("interviewer queue = %d, want 403", w.Code)
	}
	// An observer cannot invite.
	h.createRoleMember("observer@example.com", "observer")
	obs := h.login("observer@example.com", "tnt_a")
	if w, _ := h.call(http.MethodPost, "/api/applications/"+appID+"/interview-invite", obs, map[string]any{}); w.Code != http.StatusForbidden {
		t.Fatalf("observer invite = %d, want 403", w.Code)
	}
	// Unknown application is 404.
	if w, _ := h.call(http.MethodPost, "/api/applications/app_missing/interview-invite", rec, map[string]any{}); w.Code != http.StatusNotFound {
		t.Fatalf("unknown application invite = %d, want 404", w.Code)
	}
	// Without PUBLIC_BASE_URL the invite is refused (503), never a relative link.
	h.srv = h.srv.WithPublicBaseURL("")
	if w, _ := h.call(http.MethodPost, "/api/applications/"+appID+"/interview-invite", rec, map[string]any{}); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("invite without base URL = %d, want 503", w.Code)
	}
	// A job without a rubric is rejected before any session is created.
	h.srv = h.srv.WithPublicBaseURL("https://careers.example")
	w, noRubricJob := h.call(http.MethodPost, "/api/jobs", rec, map[string]any{"title": "No Rubric", "headcount": 1, "jd": "x"})
	if w.Code != http.StatusCreated {
		t.Fatalf("no-rubric job: %d %s", w.Code, w.Body.String())
	}
	w, noRubricApp := h.call(http.MethodPost, "/api/applications", rec, map[string]any{
		"job_id": noRubricJob["id"], "candidate_name": "无标准", "candidate_email": "norubric@example.com",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("no-rubric application: %d %s", w.Code, w.Body.String())
	}
	if w, body := h.call(http.MethodPost, "/api/applications/"+noRubricApp["id"].(string)+"/interview-invite", rec, map[string]any{}); w.Code != http.StatusBadRequest {
		t.Fatalf("invite without rubric = %d %v, want 400", w.Code, body)
	}
}

func hasPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && s[:len(prefix)] == prefix
}
