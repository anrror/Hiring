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
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

func ctxFor(user, tenantID string, role auth.Role) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID(tenantID))
	return auth.With(ctx, auth.Principal{UserID: user, TenantID: tenant.ID(tenantID), Role: role})
}

func setup() (*Service, *events.MemoryBus) {
	bus := events.NewMemoryBus()
	return NewService(Options{Repo: memory.NewEvalRepo(), Bus: bus, Clock: clock.Fixed{T: time.Unix(1000, 0)}}), bus
}

func draft(t *testing.T, svc *Service, ctx context.Context) *EvaluationView {
	t.Helper()
	v, err := svc.CreateDraft(ctx, CreateDraftRequest{SessionID: "int_1", RubricID: "rub_1", RubricVersion: 1, CompetencyIDs: []string{"c1", "c2"}})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestAIDraftRequiresVerbatimQuote(t *testing.T) {
	svc, _ := setup()
	ctx := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	v := draft(t, svc, ctx)
	transcript := "candidate: I built the payments platform."
	quote := domain.EvidenceItem{CompetencyID: "c1", Quote: domain.EvidenceQuote{Text: "I built the payments platform", StartMs: 1000, EndMs: 2000}}
	if _, err := svc.AttachAIDraft(ctx, v.ID, "c1", "strong", 4, []domain.EvidenceItem{quote}, transcript); err != nil {
		t.Fatalf("verbatim attach failed: %v", err)
	}
	bad := domain.EvidenceItem{CompetencyID: "c1", Quote: domain.EvidenceQuote{Text: "I built the hiring platform"}}
	if _, err := svc.AttachAIDraft(ctx, v.ID, "c1", "strong", 4, []domain.EvidenceItem{bad}, transcript); err == nil {
		t.Fatal("non-verbatim quote must be rejected")
	}
}

func TestSubmitNeedsReviewThenSucceeds(t *testing.T) {
	svc, _ := setup()
	ctx := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	v := draft(t, svc, ctx)
	if _, err := svc.Submit(ctx, v.ID, ""); err == nil {
		t.Fatal("submit without review must fail")
	}
	if _, err := svc.ReviewItem(ctx, v.ID, "c1", 4, "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReviewItem(ctx, v.ID, "c2", 5, "", nil); err != nil {
		t.Fatal(err)
	}
	out, err := svc.Submit(ctx, v.ID, "good")
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if out.Status != "submitted" {
		t.Fatalf("status = %s", out.Status)
	}
	var ae *apperr.Error
	if _, err := svc.ReviewItem(ctx, v.ID, "c1", 3, "", nil); !errors.As(err, &ae) || ae.Code != "CONFLICT" {
		t.Fatalf("post-submit review err = %v", err)
	}
}

func TestEvidenceTenantIsolation(t *testing.T) {
	svc, _ := setup()
	ctxA := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	ctxB := ctxFor("u2", "tnt_b", auth.RoleRecruiter)
	v := draft(t, svc, ctxA)
	var ae *apperr.Error
	if _, err := svc.ReviewItem(ctxB, v.ID, "c1", 4, "", nil); !errors.As(err, &ae) || ae.Code != "NOT_FOUND" {
		t.Fatalf("tenant B review err = %v, want NOT_FOUND", err)
	}
}

func TestWriteRequiresRecruiterOrAdmin(t *testing.T) {
	svc, _ := setup()
	ctx := ctxFor("u1", "tnt_a", auth.RoleInterviewer)
	if _, err := svc.CreateDraft(ctx, CreateDraftRequest{SessionID: "s", RubricID: "r", RubricVersion: 1, CompetencyIDs: []string{"c1"}}); err == nil {
		t.Fatal("interviewer must not create AI drafts")
	}
}
