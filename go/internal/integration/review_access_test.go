package integration

import (
	"errors"
	"testing"
	"time"

	evidenceapp "github.com/anrror/Hiring/go/internal/evidence/application"
	interviewapp "github.com/anrror/Hiring/go/internal/interview/application"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
)

// TestScorecardFollowsSessionVisibility verifies through the composed system
// that the Evidence read/review gate uses the same visibility rule as the
// Interview context: the conducting interviewer reads and reviews their own
// session, another interviewer is refused, auditors never read interview
// content, an invited observer reads but cannot review, and admins/recruiters
// cover the tenant.
func TestScorecardFollowsSessionVisibility(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	rec := recCtx("u1", "tnt_a")
	adm := adminCtx("a1", "tnt_a")
	rubID := seedStandardRubric(t, sys, "tnt_a")
	sess, err := sys.Interview.CreateSession(rec, interviewapp.CreateSessionRequest{
		CandidateID: "c1", JobID: "job_1", Title: "Interview", RubricID: rubID, InterviewerID: "iv1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Interview.GrantConsent(rec, sess.ID, []string{"recording", "transcribe", "ai_evaluate"}, "v1"); err != nil {
		t.Fatal(err)
	}
	eval, err := sys.Evidence.CreateDraft(rec, evidenceapp.CreateDraftRequest{
		SessionID: sess.ID, RubricID: rubID, RubricVersion: 1, CompetencyIDs: []string{"c1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var ae *apperr.Error
	// The conducting interviewer may read and review.
	iv := ContextFor("iv1", "tnt_a", string(auth.RoleInterviewer))
	if _, err := sys.Evidence.GetEvaluation(iv, eval.ID); err != nil {
		t.Fatalf("conductor read: %v", err)
	}
	if _, err := sys.Evidence.ReviewItem(iv, eval.ID, "c1", 4, "observed", nil); err != nil {
		t.Fatalf("conductor review: %v", err)
	}
	// Another interviewer cannot read or review this session.
	iv2 := ContextFor("iv2", "tnt_a", string(auth.RoleInterviewer))
	if _, err := sys.Evidence.GetEvaluation(iv2, eval.ID); !errors.As(err, &ae) || ae.Code != "FORBIDDEN" {
		t.Fatalf("other interviewer read = %v, want FORBIDDEN", err)
	}
	if _, err := sys.Evidence.ReviewItem(iv2, eval.ID, "c1", 1, "", nil); !errors.As(err, &ae) || ae.Code != "FORBIDDEN" {
		t.Fatalf("other interviewer review = %v, want FORBIDDEN", err)
	}
	// An auditor never reads interview content.
	auditor := ContextFor("aud1", "tnt_a", string(auth.RoleAuditor))
	if _, err := sys.Evidence.GetEvaluation(auditor, eval.ID); !errors.As(err, &ae) || ae.Code != "FORBIDDEN" {
		t.Fatalf("auditor read = %v, want FORBIDDEN", err)
	}
	// An observer reads only after being invited, and can never review.
	obs := ContextFor("obs1", "tnt_a", string(auth.RoleObserver))
	if _, err := sys.Evidence.GetEvaluation(obs, eval.ID); !errors.As(err, &ae) || ae.Code != "FORBIDDEN" {
		t.Fatalf("uninvited observer read = %v, want FORBIDDEN", err)
	}
	if _, err := sys.Interview.AddObserver(rec, sess.ID, "obs1"); err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Evidence.GetEvaluation(obs, eval.ID); err != nil {
		t.Fatalf("invited observer read: %v", err)
	}
	if _, err := sys.Evidence.ReviewItem(obs, eval.ID, "c1", 3, "", nil); !errors.As(err, &ae) || ae.Code != "FORBIDDEN" {
		t.Fatalf("observer review = %v, want FORBIDDEN", err)
	}
	// Recruiter and admin cover the whole tenant.
	if _, err := sys.Evidence.GetEvaluation(rec, eval.ID); err != nil {
		t.Fatalf("recruiter read: %v", err)
	}
	if _, err := sys.Evidence.GetEvaluation(adm, eval.ID); err != nil {
		t.Fatalf("admin read: %v", err)
	}
}

// TestSecondDraftRefusedInComposedSystem verifies the one-scorecard rule in the
// composed system: a second draft for the same session is 409 EVALUATION_EXISTS
// and does not alter the first scorecard.
func TestSecondDraftRefusedInComposedSystem(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	rec := recCtx("u1", "tnt_a")
	rubID := seedStandardRubric(t, sys, "tnt_a")
	sess, err := sys.Interview.CreateSession(rec, interviewReq("c1", "job_1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Interview.GrantConsent(rec, sess.ID, []string{"recording", "transcribe", "ai_evaluate"}, "v1"); err != nil {
		t.Fatal(err)
	}
	first, err := sys.Evidence.CreateDraft(rec, evidenceapp.CreateDraftRequest{
		SessionID: sess.ID, RubricID: rubID, RubricVersion: 1, CompetencyIDs: []string{"c1", "c2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Evidence.ReviewItem(rec, first.ID, "c1", 4, "ok", nil); err != nil {
		t.Fatal(err)
	}
	var ae *apperr.Error
	_, err = sys.Evidence.CreateDraft(rec, evidenceapp.CreateDraftRequest{
		SessionID: sess.ID, RubricID: rubID, RubricVersion: 1, CompetencyIDs: []string{"c1"},
	})
	if !errors.As(err, &ae) || ae.Code != "EVALUATION_EXISTS" || ae.HTTPStatus != 409 {
		t.Fatalf("second draft = %v, want 409 EVALUATION_EXISTS", err)
	}
	// The first scorecard keeps its items and its review progress.
	got, err := sys.Evidence.GetEvaluation(rec, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "in_review" || len(got.Items) != 2 || !got.Items[0].Reviewed {
		t.Fatalf("first scorecard changed: %+v", got)
	}
	// Withdrawal purges the scorecard; after fresh consent a new draft is allowed.
	if _, err := sys.Interview.WithdrawConsent(rec, sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Interview.GrantConsent(rec, sess.ID, []string{"recording", "transcribe", "ai_evaluate"}, "v1"); err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Evidence.CreateDraft(rec, evidenceapp.CreateDraftRequest{
		SessionID: sess.ID, RubricID: rubID, RubricVersion: 1, CompetencyIDs: []string{"c1"},
	}); err != nil {
		t.Fatalf("draft after withdrawal + fresh consent: %v", err)
	}
}
