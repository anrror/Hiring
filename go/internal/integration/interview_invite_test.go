package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/clock"
)

// TestInviteApplicationComposesThreeContexts verifies the cross-context
// interview-invite orchestration over the in-memory composed system: Recruiting
// supplies the application/job/candidate, Interview creates the session and
// consent link, Notifications queues the outbox message; the candidate link is
// real (it resolves through the Interview public consent path) and the
// notification references the session.
func TestInviteApplicationComposesThreeContexts(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1_700_000_000, 0)})
	rubID := seedStandardRubric(t, sys, "tnt_a")
	rec := recCtx("u1", "tnt_a")
	adm := adminCtx("a1", "tnt_a")
	job, err := sys.Recruiting.CreateJob(rec, recruitingappReq("Backend", rubID))
	if err != nil {
		t.Fatal(err)
	}
	if err := sys.Recruiting.SubmitJob(rec, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := sys.Recruiting.ApproveJob(adm, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := sys.Recruiting.PublishJob(rec, job.ID); err != nil {
		t.Fatal(err)
	}
	app, err := sys.Recruiting.CreateApplication(rec, recruitingAppReq3(job.ID, "韩梅梅", "hanmeimei@example.com"))
	if err != nil {
		t.Fatal(err)
	}

	res, err := sys.InviteApplication(rec, app.ID, "https://careers.example")
	if err != nil {
		t.Fatalf("invite: %v", err)
	}
	if res.SessionID == "" || res.CandidateLink == "" || res.Notification == nil {
		t.Fatalf("result = %+v", res)
	}
	// The session exists, is bound to the candidate/job, and carries the rubric.
	sessions, err := sys.Interview.ListSessions(rec, 20)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range sessions {
		if s.ID == res.SessionID {
			found = true
			if s.CandidateID != app.CandidateID || s.JobID != job.ID || s.RubricID != rubID {
				t.Fatalf("session = %+v", s)
			}
		}
	}
	if !found {
		t.Fatal("invited session not listed")
	}
	// The notification is queued and references the session, addressed to the
	// candidate's email, with the consent link in its body.
	if res.Notification.Status != "queued" || res.Notification.Template != "interview_consent_link" ||
		res.Notification.RefType != "session" || res.Notification.RefID != res.SessionID {
		t.Fatalf("notification = %+v", res.Notification)
	}
	if res.Notification.ToEmail != "hanmeimei@example.com" {
		t.Fatalf("to_email = %q", res.Notification.ToEmail)
	}
	if res.Notification.Link != res.CandidateLink {
		t.Fatalf("notification link = %q, want %q", res.Notification.Link, res.CandidateLink)
	}
	// Parse the token out of the link and resolve it through the public consent
	// path: the candidate can see the invited session.
	token := consentTokenFromLink(t, res.CandidateLink)
	view, err := sys.Interview.PublicConsent(recCtxCandidate(), token)
	if err != nil {
		t.Fatalf("public consent: %v", err)
	}
	if view.SessionID != res.SessionID || view.SessionStatus != "created" {
		t.Fatalf("public view = %+v", view)
	}
	// The outbox list contains the notification for admins/recruiters.
	rows, err := sys.Notifications.List(adm, 50)
	if err != nil || len(rows) == 0 {
		t.Fatalf("notifications = %+v %v", rows, err)
	}
	foundNotif := false
	for _, n := range rows {
		if n.ID == res.Notification.ID {
			foundNotif = true
		}
	}
	if !foundNotif {
		t.Fatal("invite notification not listed")
	}
	// Mark sent through the human use case.
	sent, err := sys.Notifications.MarkSent(rec, res.Notification.ID)
	if err != nil || sent.Status != "sent" {
		t.Fatalf("mark sent = %+v %v", sent, err)
	}
}

// TestInviteApplicationValidation verifies closed failures: no PUBLIC_BASE_URL,
// a missing rubric, an unknown application, an observer caller and a tenant
// that does not own the application are all rejected without creating a
// session or notification.
func TestInviteApplicationValidation(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1_700_000_000, 0)})
	adm := adminCtx("a1", "tnt_a")
	rec := recCtx("u1", "tnt_a")
	job, err := sys.Recruiting.CreateJob(rec, recruitingappReq("No Rubric", ""))
	if err != nil {
		t.Fatal(err)
	}
	app, err := sys.Recruiting.CreateApplication(rec, recruitingAppReq3(job.ID, "无标准", "norubric@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	// No base URL -> 503, no session created.
	var ae *apperr.Error
	if _, err := sys.InviteApplication(rec, app.ID, ""); !errors.As(err, &ae) || ae.Code != "PUBLIC_BASE_URL_NOT_CONFIGURED" {
		t.Fatalf("no base url err = %v", err)
	}
	// Unknown application -> 404 APPLICATION_NOT_FOUND.
	if _, err := sys.InviteApplication(rec, "app_missing", "https://careers.example"); !errors.As(err, &ae) || ae.Code != "APPLICATION_NOT_FOUND" {
		t.Fatalf("unknown app err = %v", err)
	}
	// Another tenant's recruiter cannot see the application.
	if _, err := sys.InviteApplication(recCtx("u2", "tnt_b"), app.ID, "https://careers.example"); !errors.As(err, &ae) || ae.Code != "APPLICATION_NOT_FOUND" {
		t.Fatalf("cross-tenant invite err = %v", err)
	}
	// An observer cannot invite.
	if _, err := sys.InviteApplication(ContextFor("o1", "tnt_a", "observer"), app.ID, "https://careers.example"); err == nil {
		t.Fatal("observer invited candidate")
	}
	// No rubric on the job -> 400 RUBRIC_REQUIRED before any session is created.
	if _, err := sys.InviteApplication(adm, app.ID, "https://careers.example"); !errors.As(err, &ae) || ae.Code != "RUBRIC_REQUIRED" {
		t.Fatalf("no rubric err = %v", err)
	}
	// Nothing was created in Interview or Notifications.
	if sessions, _ := sys.Interview.ListSessions(rec, 50); len(sessions) != 0 {
		t.Fatalf("failed invite left %d sessions", len(sessions))
	}
	if rows, _ := sys.Notifications.List(rec, 50); len(rows) != 0 {
		t.Fatalf("failed invite left %d notifications", len(rows))
	}
}

func recruitingAppReq3(jobID, name, email string) recruitingCreateApplicationRequest {
	return recruitingCreateApplicationRequest{JobID: jobID, CandidateName: name, CandidateEmail: email, Source: "careers"}
}

// recCtxCandidate is an unauthenticated context for the public consent lookup;
// the token itself is the credential, so no principal is attached.
func recCtxCandidate() context.Context {
	return context.Background()
}

func consentTokenFromLink(t *testing.T, link string) string {
	t.Helper()
	const marker = "/consent/"
	i := -1
	for j := 0; j+len(marker) <= len(link); j++ {
		if link[j:j+len(marker)] == marker {
			i = j
		}
	}
	if i < 0 {
		t.Fatalf("link %q has no consent token", link)
	}
	return link[i+len(marker):]
}
