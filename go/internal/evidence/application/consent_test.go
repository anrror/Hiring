package application

import (
	"context"
	"errors"
	"testing"
	"time"

	memory "github.com/anrror/Hiring/go/internal/evidence/adapters/memory"
	domain "github.com/anrror/Hiring/go/internal/evidence/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
)

type fakeConsent struct {
	allow  bool
	calls  int
	lastID string
}

func (f *fakeConsent) MustAllowAI(_ context.Context, sessionID string) error {
	f.calls++
	f.lastID = sessionID
	if !f.allow {
		return apperr.Forbidden("candidate has not consented to AI evaluation")
	}
	return nil
}

func TestCreateDraftRequiresAIConsent(t *testing.T) {
	bus := events.NewMemoryBus()
	repo := memory.NewEvalRepo()
	consent := &fakeConsent{allow: false}
	svc := NewService(Options{Repo: repo, Bus: bus, Clock: clock.Fixed{T: time.Unix(1000, 0)}, Consent: consent})
	ctx := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	_, err := svc.CreateDraft(ctx, CreateDraftRequest{SessionID: "int_1", RubricID: "r", RubricVersion: 1, CompetencyIDs: []string{"c1"}})
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != "FORBIDDEN" {
		t.Fatalf("err = %v, want FORBIDDEN", err)
	}
	if consent.calls != 1 || consent.lastID != "int_1" {
		t.Fatalf("consent reader calls=%d id=%q", consent.calls, consent.lastID)
	}
	// No draft was stored while consent was missing.
	if _, err := repo.FindBySession(ctx, "tnt_a", "int_1"); err == nil {
		t.Fatal("draft stored without consent")
	}
	consent.allow = true
	if _, err := svc.CreateDraft(ctx, CreateDraftRequest{SessionID: "int_1", RubricID: "r", RubricVersion: 1, CompetencyIDs: []string{"c1"}}); err != nil {
		t.Fatalf("draft with consent: %v", err)
	}
}

func TestAttachAIDraftRechecksConsent(t *testing.T) {
	bus := events.NewMemoryBus()
	consent := &fakeConsent{allow: true}
	svc := NewService(Options{Repo: memory.NewEvalRepo(), Bus: bus, Clock: clock.Fixed{T: time.Unix(1000, 0)}, Consent: consent})
	ctx := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	v, err := svc.CreateDraft(ctx, CreateDraftRequest{SessionID: "int_1", RubricID: "r", RubricVersion: 1, CompetencyIDs: []string{"c1"}})
	if err != nil {
		t.Fatal(err)
	}
	quote := domain.EvidenceItem{CompetencyID: "c1", Quote: domain.EvidenceQuote{Text: "I built it"}}
	transcript := "I built it"
	// Consent withdrawn between draft and attach: AI evidence must not be attached.
	consent.allow = false
	if _, err := svc.AttachAIDraft(ctx, v.ID, "c1", "strong", 4, []domain.EvidenceItem{quote}, transcript); err == nil {
		t.Fatal("AI evidence attached after consent withdrawal")
	}
	consent.allow = true
	if _, err := svc.AttachAIDraft(ctx, v.ID, "c1", "strong", 4, []domain.EvidenceItem{quote}, transcript); err != nil {
		t.Fatalf("attach after consent: %v", err)
	}
	// Human review is not an AI purpose and does not consult the AI consent gate.
	consent.allow = false
	before := consent.calls
	if _, err := svc.ReviewItem(ctx, v.ID, "c1", 4, "manual", nil); err != nil {
		t.Fatalf("human review blocked by AI consent: %v", err)
	}
	if consent.calls != before {
		t.Fatalf("human review consulted AI consent: %d -> %d", before, consent.calls)
	}
}

func TestPurgeForSessionRemovesEvaluations(t *testing.T) {
	svc, _ := setup()
	ctx := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	v := draft(t, svc, ctx)
	n, err := svc.PurgeForSession(context.Background(), "tnt_a", "int_1")
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("purged = %d, want 1", n)
	}
	if _, err := svc.ReviewItem(ctx, v.ID, "c1", 4, "", nil); err == nil {
		t.Fatal("evaluation survived purge")
	}
	// Purging again is a no-op; another tenant is untouched.
	other := ctxFor("u2", "tnt_b", auth.RoleRecruiter)
	if _, err := svc.CreateDraft(other, CreateDraftRequest{SessionID: "int_1", RubricID: "r", RubricVersion: 1, CompetencyIDs: []string{"c1"}}); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.PurgeForSession(context.Background(), "tnt_a", "int_1"); err != nil || n != 0 {
		t.Fatalf("repeat purge = %d, %v", n, err)
	}
	if _, err := svc.PurgeForSession(context.Background(), "tnt_b", "int_1"); err != nil {
		t.Fatal(err)
	}
}
