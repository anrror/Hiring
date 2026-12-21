package application

import (
	"context"
	"errors"
	"testing"

	domain "github.com/anrror/Hiring/go/internal/interview/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
)

// TestSessionLifecycleHostedByService verifies the lifecycle use cases the
// interview domain already modelled but the application layer never exposed:
// decline, start-review, complete and cancel, with their guards.
func TestSessionLifecycleHostedByService(t *testing.T) {
	svc := newTestService()
	rec := authedCtx("u1", "tnt_a", auth.RoleRecruiter)
	v, err := svc.CreateSession(rec, CreateSessionRequest{CandidateID: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	// StartReview without consent and without manual mode is refused.
	var ae *apperr.Error
	if _, err := svc.StartReview(rec, v.ID); !errors.As(err, &ae) || ae.Code != "CONFLICT" {
		t.Fatalf("start review without consent = %v, want CONFLICT", err)
	}
	// Decline makes the session manual-only:
	declined, err := svc.DeclineConsent(rec, v.ID)
	if err != nil {
		t.Fatalf("decline: %v", err)
	}
	if declined.Consent.State != "declined" || !declined.ManualMode {
		t.Fatalf("declined view = %+v", declined)
	}
	// Manual mode can start review.
	started, err := svc.StartReview(rec, v.ID)
	if err != nil {
		t.Fatalf("start review in manual mode: %v", err)
	}
	if started.Status != "in_review" {
		t.Fatalf("status = %s", started.Status)
	}
	// Complete finalises; further consent changes are terminal.
	done, err := svc.Complete(rec, v.ID)
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if done.Status != "completed" {
		t.Fatalf("status = %s", done.Status)
	}
	if _, err := svc.DeclineConsent(rec, v.ID); err == nil {
		t.Fatal("decline on completed session accepted")
	}
	if _, err := svc.Cancel(rec, v.ID); err == nil {
		t.Fatal("cancel on completed session accepted")
	}
	// A fresh session can be cancelled; cancelled is terminal too.
	v2, _ := svc.CreateSession(rec, CreateSessionRequest{CandidateID: "c2"})
	if _, err := svc.Cancel(rec, v2.ID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := svc.Complete(rec, v2.ID); err == nil {
		t.Fatal("complete on cancelled session accepted")
	}
}

func TestObserverAddAndRemove(t *testing.T) {
	svc := newTestService()
	rec := authedCtx("u1", "tnt_a", auth.RoleRecruiter)
	v, _ := svc.CreateSession(rec, CreateSessionRequest{CandidateID: "c1"})
	added, err := svc.AddObserver(rec, v.ID, "u_obs")
	if err != nil {
		t.Fatal(err)
	}
	if len(added.Observers) != 1 || added.Observers[0] != "u_obs" {
		t.Fatalf("observers = %v", added.Observers)
	}
	// Removing an existing grant succeeds; removing it again is NOT_FOUND.
	removed, err := svc.RemoveObserver(rec, v.ID, "u_obs")
	if err != nil {
		t.Fatalf("remove observer: %v", err)
	}
	if len(removed.Observers) != 0 {
		t.Fatalf("observers after remove = %v", removed.Observers)
	}
	var ae *apperr.Error
	if _, err := svc.RemoveObserver(rec, v.ID, "u_obs"); !errors.As(err, &ae) || ae.Code != "NOT_FOUND" {
		t.Fatalf("second remove = %v, want NOT_FOUND", err)
	}
	// Interviewers/observers cannot manage observers.
	iv := authedCtx("i1", "tnt_a", auth.RoleInterviewer)
	if _, err := svc.AddObserver(iv, v.ID, "u_x"); !errors.As(err, &ae) || ae.Code != "FORBIDDEN" {
		t.Fatalf("interviewer add observer = %v", err)
	}
	// Cross-tenant session is NOT_FOUND.
	other := authedCtx("u9", "tnt_b", auth.RoleRecruiter)
	if _, err := svc.RemoveObserver(other, v.ID, "u_obs"); !errors.As(err, &ae) || ae.Code != "NOT_FOUND" {
		t.Fatalf("cross-tenant remove = %v", err)
	}
}

// TestSessionVisibilityByRole verifies content visibility: auditors see no
// interview content, observers only sessions they were added to, interviewers
// only sessions they conduct, admins and recruiters the whole tenant.
func TestSessionVisibilityByRole(t *testing.T) {
	svc := newTestService()
	rec := authedCtx("u1", "tnt_a", auth.RoleRecruiter)
	s1, _ := svc.CreateSession(rec, CreateSessionRequest{CandidateID: "c1", InterviewerID: "i1"})
	if _, err := svc.CreateSession(rec, CreateSessionRequest{CandidateID: "c2", InterviewerID: "i2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddObserver(rec, s1.ID, "o1"); err != nil {
		t.Fatal(err)
	}
	// Interviewer i1 sees only s1; i2 sees only the other session.
	i1 := authedCtx("i1", "tnt_a", auth.RoleInterviewer)
	rows, err := svc.ListSessions(i1, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != s1.ID {
		t.Fatalf("interviewer i1 sees %+v", rows)
	}
	// Observer o1 sees only the session it was granted.
	o1 := authedCtx("o1", "tnt_a", auth.RoleObserver)
	rows, err = svc.ListSessions(o1, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != s1.ID {
		t.Fatalf("observer sees %+v", rows)
	}
	// Observer o2 was never added: sees nothing.
	o2 := authedCtx("o2", "tnt_a", auth.RoleObserver)
	rows, err = svc.ListSessions(o2, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("uninvited observer sees %+v", rows)
	}
	// Auditor sees no interview content.
	auditor := authedCtx("au1", "tnt_a", auth.RoleAuditor)
	rows, err = svc.ListSessions(auditor, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("auditor sees %+v", rows)
	}
	// Transcript read follows the same visibility: the observer may read, the
	// auditor may not.
	if _, err := svc.LatestTranscript(o1, s1.ID); err == nil {
		// No transcript yet: NOT_FOUND is expected, not FORBIDDEN.
		t.Log("observer transcript read: no transcript stored")
	} else {
		var ae *apperr.Error
		if errors.As(err, &ae) && ae.Code == "FORBIDDEN" {
			t.Fatalf("observer denied transcript access: %v", err)
		}
	}
	if _, err := svc.LatestTranscript(auditor, s1.ID); err == nil {
		t.Fatal("auditor read a transcript")
	}
	// Admin and recruiter see everything.
	adm := authedCtx("a1", "tnt_a", auth.RoleAdmin)
	rows, err = svc.ListSessions(adm, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("admin sees %d sessions", len(rows))
	}
	_ = context.Background
	_ = domain.SessionCreated
}
