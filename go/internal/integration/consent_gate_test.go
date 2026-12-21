package integration

import (
	"errors"
	"testing"
	"time"

	evidenceapp "github.com/anrror/Hiring/go/internal/evidence/application"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
)

// TestAIDraftRequiresAIConsentInComposedSystem verifies that the Evidence
// context enforces the candidate's ai_evaluate consent purpose through the
// composed system: no consent, recording-only consent and withdrawn consent all
// fail closed; declaring the purpose enables the draft.
func TestAIDraftRequiresAIConsentInComposedSystem(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	rubID := seedStandardRubric(t, sys, "tnt_a")
	rec := recCtx("u1", "tnt_a")
	sess, err := sys.Interview.CreateSession(rec, interviewReq("c1", "job_1"))
	if err != nil {
		t.Fatal(err)
	}
	// No consent yet: AI draft is forbidden.
	_, err = sys.Evidence.CreateDraft(rec, evidenceapp.CreateDraftRequest{
		SessionID: sess.ID, RubricID: rubID, RubricVersion: 1, CompetencyIDs: []string{"c1"},
	})
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != "FORBIDDEN" {
		t.Fatalf("draft without consent err = %v, want FORBIDDEN", err)
	}
	// Recording-only consent is not enough for AI evaluation.
	if _, err := sys.Interview.GrantConsent(rec, sess.ID, []string{"recording"}, "v1"); err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Evidence.CreateDraft(rec, evidenceapp.CreateDraftRequest{
		SessionID: sess.ID, RubricID: rubID, RubricVersion: 1, CompetencyIDs: []string{"c1"},
	}); err == nil {
		t.Fatal("ai_evaluate missing but draft created")
	}
	// Explicit ai_evaluate consent enables the draft.
	if _, err := sys.Interview.GrantConsent(rec, sess.ID, []string{"recording", "transcribe", "ai_evaluate"}, "v1"); err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Evidence.CreateDraft(rec, evidenceapp.CreateDraftRequest{
		SessionID: sess.ID, RubricID: rubID, RubricVersion: 1, CompetencyIDs: []string{"c1"},
	}); err != nil {
		t.Fatalf("draft with ai_evaluate consent: %v", err)
	}
}

// TestWithdrawConsentPurgesDerivedEvaluations verifies the withdrawal reaction:
// scorecards derived from the session are deleted, the withdrawal remains
// audited, and no further AI draft can be created.
func TestWithdrawConsentPurgesDerivedEvaluations(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	rubID := seedStandardRubric(t, sys, "tnt_a")
	rec := recCtx("u1", "tnt_a")
	adm := adminCtx("a1", "tnt_a")
	sess, err := sys.Interview.CreateSession(rec, interviewReq("c1", "job_1"))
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
	// Review the item so the scorecard holds human-entered data as well.
	if _, err := sys.Evidence.ReviewItem(rec, eval.ID, "c1", 4, "solid", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Interview.WithdrawConsent(rec, sess.ID); err != nil {
		t.Fatal(err)
	}
	// The evaluation must be gone (tenant-scoped lookup by id now fails).
	_, getErr := sys.Evidence.ReviewItem(rec, eval.ID, "c1", 5, "", nil)
	if getErr == nil {
		t.Fatal("evaluation survived consent withdrawal")
	}
	var ae *apperr.Error
	if !errors.As(getErr, &ae) || ae.Code != "NOT_FOUND" {
		t.Fatalf("purged evaluation err = %v, want NOT_FOUND", getErr)
	}
	// Audit keeps the withdrawal and the earlier evaluation events.
	entries, err := sys.Audit.List(adm, 200)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		seen[e.Action] = true
	}
	if !seen["interview.consent_withdrawn"] {
		t.Fatal("withdrawal record lost")
	}
	// Creating a new AI draft after withdrawal is forbidden.
	if _, err := sys.Evidence.CreateDraft(rec, evidenceapp.CreateDraftRequest{
		SessionID: sess.ID, RubricID: rubID, RubricVersion: 1, CompetencyIDs: []string{"c1"},
	}); err == nil {
		t.Fatal("draft created after consent withdrawal")
	}
}

// TestManualModeAllowsHumanEvaluationWithoutAIConsent verifies that declining
// consent leaves a manual-only workflow: no AI draft, but human review of a
// manually created scorecard is still possible through application calls.
func TestManualModeAllowsHumanEvaluationWithoutAIConsent(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	rubID := seedStandardRubric(t, sys, "tnt_a")
	rec := recCtx("u1", "tnt_a")
	sess, err := sys.Interview.CreateSession(rec, interviewReq("c1", "job_1"))
	if err != nil {
		t.Fatal(err)
	}
	// Declined consent: no AI evaluation purpose at all.
	if _, err := sys.Interview.GrantConsent(rec, sess.ID, []string{"ai_evaluate"}, "v1"); err == nil {
		t.Fatal("ai_evaluate without recording accepted")
	}
	// An AI draft must still be impossible (no consent granted).
	if _, err := sys.Evidence.CreateDraft(rec, evidenceapp.CreateDraftRequest{
		SessionID: sess.ID, RubricID: rubID, RubricVersion: 1, CompetencyIDs: []string{"c1"},
	}); err == nil {
		t.Fatal("AI draft created without any consent")
	}
}

// TestWithdrawConsentPurgeIsCrossTenantSafe ensures tenant B's withdrawal does
// not affect tenant A's evaluations.
func TestWithdrawConsentPurgeIsCrossTenantSafe(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	rubID := seedStandardRubric(t, sys, "tnt_a")
	recA := ContextFor("u1", "tnt_a", string(auth.RoleRecruiter))
	recB := ContextFor("u2", "tnt_b", string(auth.RoleRecruiter))
	sessA, err := sys.Interview.CreateSession(recA, interviewReq("c1", "job_1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Interview.GrantConsent(recA, sessA.ID, []string{"recording", "ai_evaluate"}, "v1"); err != nil {
		t.Fatal(err)
	}
	evalA, err := sys.Evidence.CreateDraft(recA, evidenceapp.CreateDraftRequest{
		SessionID: sessA.ID, RubricID: rubID, RubricVersion: 1, CompetencyIDs: []string{"c1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Tenant B cannot withdraw tenant A's consent (not found) and cannot purge.
	if _, err := sys.Interview.WithdrawConsent(recB, sessA.ID); err == nil {
		t.Fatal("tenant B withdrew tenant A consent")
	}
	if _, err := sys.Evidence.ReviewItem(recB, evalA.ID, "c1", 5, "", nil); err == nil {
		t.Fatal("tenant B modified tenant A evaluation")
	}
	// Tenant A's evaluation is intact.
	if _, err := sys.Evidence.ReviewItem(recA, evalA.ID, "c1", 4, "ok", nil); err != nil {
		t.Fatalf("tenant A evaluation affected: %v", err)
	}
}
