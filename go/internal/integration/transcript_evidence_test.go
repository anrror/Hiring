package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	evidenceapp "github.com/anrror/Hiring/go/internal/evidence/application"
	evidencedomain "github.com/anrror/Hiring/go/internal/evidence/domain"
	interviewdomain "github.com/anrror/Hiring/go/internal/interview/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/clock"
)

// TestAIDraftQuotesMustMatchStoredTranscript verifies the evidence chain:
// a quote is only accepted when it appears in the transcript that was actually
// stored for the session; a caller-supplied transcript is ignored.
func TestAIDraftQuotesMustMatchStoredTranscript(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	rubID := seedStandardRubric(t, sys, "tnt_a")
	rec := recCtx("u1", "tnt_a")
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
	quote := evidencedomain.EvidenceItem{
		CompetencyID: "c1",
		Quote:        evidencedomain.EvidenceQuote{Text: "I built the payments platform"},
	}
	// No transcript stored yet: AI evidence cannot be attached even though the
	// caller supplies a transcript_text that contains the quote.
	if _, err := sys.Evidence.AttachAIDraft(rec, eval.ID, "c1", "strong", 4, []evidencedomain.EvidenceItem{quote}, "I built the payments platform"); err == nil {
		t.Fatal("AI draft attached without a stored transcript")
	}
	// Store a real transcript for the session.
	if _, err := sys.Interview.AddTranscript(rec, sess.ID, "mock", []interviewdomain.TranscriptSegment{
		{Speaker: "interviewer", StartMs: 0, EndMs: 500, Text: "Tell me about your project."},
		{Speaker: "candidate", StartMs: 500, EndMs: 1500, Text: "I built the payments platform across three teams."},
	}); err != nil {
		t.Fatalf("add transcript: %v", err)
	}
	// A quote that is not in the stored transcript is rejected even if the caller
	// supplies a fake transcript containing it.
	fake := evidencedomain.EvidenceItem{
		CompetencyID: "c1",
		Quote:        evidencedomain.EvidenceQuote{Text: "I led the entire company"},
	}
	if _, err := sys.Evidence.AttachAIDraft(rec, eval.ID, "c1", "strong", 4, []evidencedomain.EvidenceItem{fake}, "I led the entire company"); err == nil {
		t.Fatal("quote from caller-supplied transcript accepted")
	}
	// A quote present in the stored transcript is accepted; the supplied
	// transcript text is ignored.
	if _, err := sys.Evidence.AttachAIDraft(rec, eval.ID, "c1", "strong", 4, []evidencedomain.EvidenceItem{quote}, "completely unrelated supplied text"); err != nil {
		t.Fatalf("verbatim stored quote rejected: %v", err)
	}
	// The attached evidence is visible through review flow (the human sets the
	// final score).
	view, err := sys.Evidence.ReviewItem(rec, eval.ID, "c1", 4, "solid", nil)
	if err != nil {
		t.Fatal(err)
	}
	if view.ID == "" {
		t.Fatal("empty evaluation view")
	}
}

// TestTranscriptLatestVersionIsUsedForVerification verifies that a new
// transcript version becomes the source of truth for subsequent evidence.
func TestTranscriptLatestVersionIsUsedForVerification(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	rubID := seedStandardRubric(t, sys, "tnt_a")
	rec := recCtx("u1", "tnt_a")
	sess, _ := sys.Interview.CreateSession(rec, interviewReq("c1", "job_1"))
	if _, err := sys.Interview.GrantConsent(rec, sess.ID, []string{"recording", "transcribe", "ai_evaluate"}, "v1"); err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Interview.AddTranscript(rec, sess.ID, "mock", []interviewdomain.TranscriptSegment{
		{Speaker: "candidate", Text: "I owned the checkout service"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Interview.AddTranscript(rec, sess.ID, "mock", []interviewdomain.TranscriptSegment{
		{Speaker: "candidate", Text: "I owned the search service"},
	}); err != nil {
		t.Fatal(err)
	}
	eval, _ := sys.Evidence.CreateDraft(rec, evidenceapp.CreateDraftRequest{
		SessionID: sess.ID, RubricID: rubID, RubricVersion: 1, CompetencyIDs: []string{"c1"},
	})
	oldQuote := evidencedomain.EvidenceItem{
		CompetencyID: "c1", Quote: evidencedomain.EvidenceQuote{Text: "I owned the checkout service"},
	}
	if _, err := sys.Evidence.AttachAIDraft(rec, eval.ID, "c1", "strong", 3, []evidencedomain.EvidenceItem{oldQuote}, ""); err == nil {
		t.Fatal("quote from superseded transcript version accepted")
	}
	newQuote := evidencedomain.EvidenceItem{
		CompetencyID: "c1", Quote: evidencedomain.EvidenceQuote{Text: "I owned the search service"},
	}
	if _, err := sys.Evidence.AttachAIDraft(rec, eval.ID, "c1", "strong", 3, []evidencedomain.EvidenceItem{newQuote}, ""); err != nil {
		t.Fatalf("latest transcript quote rejected: %v", err)
	}
}

// TestWithdrawConsentPurgesTranscripts verifies the withdrawal reaction deletes
// stored transcripts in addition to scorecards, across tenants safely.
func TestWithdrawConsentPurgesTranscripts(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	rec := recCtx("u1", "tnt_a")
	sess, _ := sys.Interview.CreateSession(rec, interviewReq("c1", "job_1"))
	if _, err := sys.Interview.GrantConsent(rec, sess.ID, []string{"recording", "transcribe", "ai_evaluate"}, "v1"); err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Interview.AddTranscript(rec, sess.ID, "mock", []interviewdomain.TranscriptSegment{
		{Speaker: "candidate", Text: "sensitive speech"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Interview.WithdrawConsent(rec, sess.ID); err != nil {
		t.Fatal(err)
	}
	_, err := sys.Interview.LatestTranscript(rec, sess.ID)
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != "NOT_FOUND" {
		t.Fatalf("transcript survived withdrawal: %v", err)
	}
	// The withdrawal and the earlier transcript event remain in the audit chain,
	// and the audit payload never contains the speech.
	adm := adminCtx("a1", "tnt_a")
	entries, err := sys.Audit.List(adm, 200)
	if err != nil {
		t.Fatal(err)
	}
	seenWithdraw, seenTranscript := false, false
	for _, e := range entries {
		if e.Action == "interview.consent_withdrawn" {
			seenWithdraw = true
		}
		if e.Action == "interview.transcript_added" {
			seenTranscript = true
		}
		if e.Metadata != nil {
			if _, leaked := e.Metadata["text"]; leaked {
				t.Fatal("transcript text leaked into audit metadata")
			}
		}
	}
	if !seenWithdraw || !seenTranscript {
		t.Fatalf("audit records missing: withdraw=%v transcript=%v", seenWithdraw, seenTranscript)
	}
	// Another tenant's transcript is unaffected by this withdrawal.
	recB := recCtx("u2", "tnt_b")
	sessB, _ := sys.Interview.CreateSession(recB, interviewReq("c2", "job_1"))
	if _, err := sys.Interview.GrantConsent(recB, sessB.ID, []string{"recording", "transcribe"}, "v1"); err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Interview.AddTranscript(recB, sessB.ID, "mock", []interviewdomain.TranscriptSegment{{Speaker: "candidate", Text: "tenant b speech"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Interview.WithdrawConsent(rec, sess.ID); err != nil {
		// already withdrawn: expect conflict, but must not affect tenant B
		_ = err
	}
	if _, err := sys.Interview.LatestTranscript(recB, sessB.ID); err != nil {
		t.Fatalf("tenant B transcript affected by tenant A withdrawal: %v", err)
	}
	_ = context.Background
}
