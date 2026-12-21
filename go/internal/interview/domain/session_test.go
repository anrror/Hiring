package domain

import (
	"errors"
	"testing"
	"time"
)

func validInput() CreateSessionInput {
	return CreateSessionInput{
		TenantID:    "tnt_a",
		Title:       "Backend interview",
		JobID:       "job_1",
		Candidate:   CandidateRef{TenantID: "tnt_a", ID: "cand_1"},
		Interviewer: "u_1",
		RubricID:    "rub_1",
		Now:         time.Unix(1000, 0),
	}
}

func TestNewSessionValid(t *testing.T) {
	s, err := NewSession(validInput())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if s.Status() != SessionCreated {
		t.Fatalf("status = %s, want created", s.Status())
	}
	if s.ID() == "" {
		t.Fatal("id must be generated server-side")
	}
	if s.TenantID() != "tnt_a" {
		t.Fatalf("tenant = %s", s.TenantID())
	}
	if len(s.Events()) != 1 || s.Events()[0].Name != "interview.session_created" {
		t.Fatalf("expected session_created event, got %+v", s.Events())
	}
}

func TestNewSessionRejectsCrossTenantCandidate(t *testing.T) {
	in := validInput()
	in.Candidate.TenantID = "tnt_b"
	if _, err := NewSession(in); err == nil {
		t.Fatal("expected cross-tenant candidate to be rejected")
	}
}

func TestNewSessionRejectsMissingTenant(t *testing.T) {
	in := validInput()
	in.TenantID = ""
	if _, err := NewSession(in); err == nil {
		t.Fatal("expected missing tenant to be rejected")
	}
}

func TestNewSessionRequiresInterviewer(t *testing.T) {
	in := validInput()
	in.Interviewer = ""
	if _, err := NewSession(in); err == nil {
		t.Fatal("expected missing interviewer to be rejected")
	}
}

func TestGrantConsentRequiresRecording(t *testing.T) {
	s, _ := NewSession(validInput())
	if err := s.GrantConsent([]ConsentScope{ScopeAIEval}, "v1", time.Unix(1001, 0)); err == nil {
		t.Fatal("expected consent without recording to be rejected")
	}
	if s.Consent().State != ConsentNone {
		t.Fatalf("state changed after rejected consent: %s", s.Consent().State)
	}
}

func TestGrantConsentMovesToConsented(t *testing.T) {
	s, _ := NewSession(validInput())
	err := s.GrantConsent([]ConsentScope{ScopeRecording, ScopeTranscribe, ScopeAIEval}, "v1", time.Unix(1001, 0))
	if err != nil {
		t.Fatalf("grant: %v", err)
	}
	if s.Status() != SessionConsented {
		t.Fatalf("status = %s, want consented", s.Status())
	}
	if !s.Consent().Allows(ScopeAIEval) {
		t.Fatal("ai_evaluate should be allowed")
	}
}

func TestDeclineConsentEnablesManualMode(t *testing.T) {
	s, _ := NewSession(validInput())
	if err := s.DeclineConsent(time.Unix(1001, 0)); err != nil {
		t.Fatalf("decline: %v", err)
	}
	if !s.ManualMode() {
		t.Fatal("declined consent must force manual mode")
	}
	if err := s.StartReview(time.Unix(1002, 0)); err != nil {
		t.Fatalf("manual review should be allowed after decline: %v", err)
	}
}

func TestNoConsentCannotStartAIReview(t *testing.T) {
	s, _ := NewSession(validInput())
	if err := s.StartReview(time.Unix(1001, 0)); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("err = %v, want ErrConsentRequired", err)
	}
}

func TestWithdrawConsentAfterGrant(t *testing.T) {
	s, _ := NewSession(validInput())
	if err := s.GrantConsent([]ConsentScope{ScopeRecording}, "v1", time.Unix(1001, 0)); err != nil {
		t.Fatal(err)
	}
	if err := s.WithdrawConsent(time.Unix(1002, 0)); err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if s.Consent().State != ConsentWithdrawn || !s.ManualMode() {
		t.Fatalf("state=%s manual=%v", s.Consent().State, s.ManualMode())
	}
	if s.Consent().Allows(ScopeRecording) {
		t.Fatal("withdrawn consent must not allow recording")
	}
}

func TestWithdrawConsentWithoutGrantIsRejected(t *testing.T) {
	s, _ := NewSession(validInput())
	if err := s.WithdrawConsent(time.Unix(1001, 0)); err == nil {
		t.Fatal("expected withdraw without grant to fail")
	}
}

func TestReviewAndComplete(t *testing.T) {
	s, _ := NewSession(validInput())
	_ = s.GrantConsent([]ConsentScope{ScopeRecording}, "v1", time.Unix(1001, 0))
	if err := s.StartReview(time.Unix(1002, 0)); err != nil {
		t.Fatalf("review: %v", err)
	}
	if err := s.Complete(time.Unix(1003, 0)); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if err := s.Cancel(time.Unix(1004, 0)); !errors.Is(err, ErrIllegalTransition) {
		t.Fatalf("cancel after complete err = %v, want ErrIllegalTransition", err)
	}
	if _, ok := s.Events()[len(s.Events())-1].Payload.(map[string]any); !ok {
		t.Fatal("event payload missing")
	}
}

func TestCompletedSessionRejectsConsentChange(t *testing.T) {
	s, _ := NewSession(validInput())
	_ = s.GrantConsent([]ConsentScope{ScopeRecording}, "v1", time.Unix(1001, 0))
	_ = s.StartReview(time.Unix(1002, 0))
	_ = s.Complete(time.Unix(1003, 0))
	if err := s.WithdrawConsent(time.Unix(1004, 0)); !errors.Is(err, ErrTerminal) {
		t.Fatalf("withdraw after complete err = %v, want ErrTerminal", err)
	}
}

func TestObserveAddRemove(t *testing.T) {
	s, _ := NewSession(validInput())
	if err := s.AddObserver("u_9"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddObserver("u_9"); err != nil {
		t.Fatal("duplicate observer should be idempotent")
	}
	if len(s.Observers()) != 1 {
		t.Fatalf("observers = %v", s.Observers())
	}
	s.RemoveObserver("u_9")
	if len(s.Observers()) != 0 {
		t.Fatalf("observers after remove = %v", s.Observers())
	}
}

func TestVersionAdvancesOnMutations(t *testing.T) {
	s, _ := NewSession(validInput())
	start := s.Version()
	if err := s.GrantConsent([]ConsentScope{ScopeRecording}, "v1", time.Unix(1001, 0)); err != nil {
		t.Fatal(err)
	}
	if s.Version() <= start {
		t.Fatalf("version did not advance: %d -> %d", start, s.Version())
	}
}

func TestRehydrateDoesNotEmitEvents(t *testing.T) {
	s, _ := NewSession(validInput())
	_ = s.GrantConsent([]ConsentScope{ScopeRecording}, "v1", time.Unix(1001, 0))
	restored := Rehydrate(RehydrateInput{
		ID: s.ID(), TenantID: s.TenantID(), Title: s.Title(), Candidate: s.Candidate(),
		Interviewer: s.Interviewer(), Status: s.Status(), Consent: s.Consent(),
		Observers: s.Observers(), Version: s.Version(), CreatedAt: s.CreatedAt(), UpdatedAt: s.UpdatedAt(),
	})
	if len(restored.Events()) != 0 {
		t.Fatalf("rehydrated aggregate emitted events: %+v", restored.Events())
	}
	if restored.Status() != SessionConsented || restored.Consent().State != ConsentGranted {
		t.Fatal("rehydrate lost state")
	}
	if restored.Version() != s.Version() {
		t.Fatalf("version = %d, want %d", restored.Version(), s.Version())
	}
}
