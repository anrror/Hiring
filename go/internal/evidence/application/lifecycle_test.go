package application

import (
	"context"
	"errors"
	"testing"

	domain "github.com/anrror/Hiring/go/internal/evidence/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
)

// TestOneScorecardPerSession verifies the durable business invariant: a session
// has exactly one live scorecard. A second draft is refused with the Node
// product's code EVALUATION_EXISTS; after a purge (consent withdrawal) a new
// draft is possible again.
func TestOneScorecardPerSession(t *testing.T) {
	svc, _ := setup()
	ctx := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	first := draft(t, svc, ctx)
	var ae *apperr.Error
	if _, err := svc.CreateDraft(ctx, CreateDraftRequest{SessionID: "int_1", RubricID: "rub_1", RubricVersion: 1, CompetencyIDs: []string{"c1"}}); !errors.As(err, &ae) || ae.Code != "EVALUATION_EXISTS" {
		t.Fatalf("second draft err = %v, want EVALUATION_EXISTS", err)
	}
	if ae.HTTPStatus != 409 {
		t.Fatalf("second draft status = %d", ae.HTTPStatus)
	}
	// The first scorecard is untouched by the refused attempt.
	got, err := svc.GetEvaluation(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 2 || got.Items[0].CompetencyID != "c1" {
		t.Fatalf("scorecard changed: %+v", got.Items)
	}
	// Purge (consent withdrawal) removes it; a new draft with fresh consent works.
	if _, err := svc.PurgeForSession(context.Background(), "tnt_a", "int_1"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateDraft(ctx, CreateDraftRequest{SessionID: "int_1", RubricID: "rub_1", RubricVersion: 1, CompetencyIDs: []string{"c1"}}); err != nil {
		t.Fatalf("draft after purge: %v", err)
	}
}

// TestEvaluationViewExposesEvidenceAndReview verifies a reviewer can read back
// the full scorecard: AI suggestion + quotes, human review with reviewer and
// timestamps, and the submission record.
func TestEvaluationViewExposesEvidenceAndReview(t *testing.T) {
	svc, _ := setup()
	ctx := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	v := draft(t, svc, ctx)
	quote := domain.EvidenceItem{
		CompetencyID: "c1",
		Quote:        domain.EvidenceQuote{Text: "I built the payments platform", StartMs: 100, EndMs: 900, Speaker: "candidate"},
		Confidence:   0.9, Source: "ai",
	}
	if _, err := svc.AttachAIDraft(ctx, v.ID, "c1", "strong signal", 4, []domain.EvidenceItem{quote}, "I built the payments platform at scale"); err != nil {
		t.Fatal(err)
	}
	reviewed, err := svc.ReviewItem(ctx, v.ID, "c1", 5, "verified", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(reviewed.Items) != 2 {
		t.Fatalf("items = %d", len(reviewed.Items))
	}
	got, err := svc.GetEvaluation(ctx, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.RubricID != "rub_1" || got.RubricVersion != 1 || got.Status != "in_review" {
		t.Fatalf("header = %+v", got)
	}
	c1 := got.Items[0]
	if c1.AIScore != 4 || c1.AIComment != "strong signal" || len(c1.AIItems) != 1 {
		t.Fatalf("AI part not exposed: %+v", c1)
	}
	if c1.AIItems[0].Text != "I built the payments platform" || c1.AIItems[0].StartMs != 100 || c1.AIItems[0].EndMs != 900 || c1.AIItems[0].Speaker != "candidate" {
		t.Fatalf("quote not exposed: %+v", c1.AIItems[0])
	}
	if c1.Score != 5 || c1.ReviewedBy != "u1" || c1.HumanComment != "verified" || c1.ReviewedAt == nil {
		t.Fatalf("review not exposed: %+v", c1)
	}
	// Second competency was not reviewed: AI suggestion is absent.
	c2 := got.Items[1]
	if c2.Reviewed || c2.AIScore != 0 || c2.ReviewedBy != "" {
		t.Fatalf("unreviewed item = %+v", c2)
	}
	// After submit the summary and submitter are visible.
	if _, err := svc.ReviewItem(ctx, v.ID, "c2", 4, "", nil); err != nil {
		t.Fatal(err)
	}
	submitted, err := svc.Submit(ctx, v.ID, "good hire signal")
	if err != nil {
		t.Fatal(err)
	}
	if submitted.Summary != "good hire signal" || submitted.SubmittedBy != "u1" || submitted.SubmittedAt == nil {
		t.Fatalf("submission = %+v", submitted)
	}
	// Cross-tenant read is NOT_FOUND.
	other := ctxFor("u2", "tnt_b", auth.RoleRecruiter)
	var ae *apperr.Error
	if _, err := svc.GetEvaluation(other, v.ID); !errors.As(err, &ae) || ae.Code != "NOT_FOUND" {
		t.Fatalf("cross-tenant get = %v", err)
	}
}

// TestGetEvaluationRequiresRoleGuardFailsClosed verifies unauthenticated reads
// are refused by the same guard the other scorecard use cases use.
func TestGetEvaluationRequiresAuth(t *testing.T) {
	svc, _ := setup()
	ctx := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	v := draft(t, svc, ctx)
	var ae *apperr.Error
	if _, err := svc.GetEvaluation(context.Background(), v.ID); !errors.As(err, &ae) || ae.Code != "UNAUTHENTICATED" {
		t.Fatalf("unauthenticated get = %v", err)
	}
}
