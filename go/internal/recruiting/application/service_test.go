package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
	memory "github.com/anrror/Hiring/go/internal/recruiting/adapters/memory"
	domain "github.com/anrror/Hiring/go/internal/recruiting/domain"
)

func ctxFor(user, tenantID string, role auth.Role) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID(tenantID))
	return auth.With(ctx, auth.Principal{UserID: user, TenantID: tenant.ID(tenantID), Role: role})
}

func setup() (*Service, *memory.Store, *events.MemoryBus) {
	store := memory.NewStore()
	bus := events.NewMemoryBus()
	svc := NewService(Options{Jobs: store.Jobs(), Cands: store.Candidates(), Apps: store.Applications(), Offers: store.Offers(), Bus: bus, Clock: clock.Fixed{T: time.Unix(1000, 0)}})
	return svc, store, bus
}

func readyJob(t *testing.T, svc *Service, rec context.Context) string {
	t.Helper()
	adm := ctxFor("a1", "tnt_a", auth.RoleAdmin)
	j, err := svc.CreateJob(rec, CreateJobRequest{Title: "Backend", Headcount: 2, JD: "JD", RubricID: "rub_1", Requirements: []string{"Go"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SubmitJob(rec, j.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.ApproveJob(adm, j.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.PublishJob(rec, j.ID); err != nil {
		t.Fatal(err)
	}
	return j.ID
}

func TestJobApprovalAndPublishRequiresAdmin(t *testing.T) {
	svc, _, _ := setup()
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	adm := ctxFor("a1", "tnt_a", auth.RoleAdmin)
	j, err := svc.CreateJob(rec, CreateJobRequest{Title: "Backend", Headcount: 1, JD: "JD", RubricID: "rub"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SubmitJob(rec, j.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.ApproveJob(rec, j.ID); err == nil {
		t.Fatal("recruiter must not approve job")
	}
	if err := svc.ApproveJob(adm, j.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.PublishJob(rec, j.ID); err != nil {
		t.Fatal(err)
	}
}

func TestCreateApplicationAndOfferFlow(t *testing.T) {
	svc, _, _ := setup()
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	adm := ctxFor("a1", "tnt_a", auth.RoleAdmin)
	jobID := readyJob(t, svc, rec)
	app, err := svc.CreateApplication(rec, CreateApplicationRequest{JobID: jobID, CandidateName: "Alice", CandidateEmail: "a@example.com", Source: "careers"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MoveApplication(rec, app.ID, domain.StageScreening); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MoveApplication(rec, app.ID, domain.StageInterview); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MoveApplication(rec, app.ID, domain.StageOffer); err != nil {
		t.Fatal(err)
	}
	offer, err := svc.CreateOffer(rec, CreateOfferRequest{ApplicationID: app.ID, BaseSalaryFen: 5000000, BonusMonths: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SubmitOffer(rec, offer.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.ApproveOffer(rec, offer.ID); err == nil {
		t.Fatal("recruiter must not approve offer")
	}
	if err := svc.ApproveOffer(adm, offer.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.AcceptOffer(rec, offer.ID); err == nil {
		t.Fatal("accept requires sent state")
	}
}

func TestTenantIsolationOnOffer(t *testing.T) {
	svc, _, _ := setup()
	recA := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	recB := ctxFor("u2", "tnt_b", auth.RoleRecruiter)
	jobID := readyJob(t, svc, recA)
	app, _ := svc.CreateApplication(recA, CreateApplicationRequest{JobID: jobID, CandidateName: "Alice", Source: "careers"})
	_, _ = svc.MoveApplication(recA, app.ID, domain.StageScreening)
	_, _ = svc.MoveApplication(recA, app.ID, domain.StageInterview)
	offer, err := svc.CreateOffer(recA, CreateOfferRequest{ApplicationID: app.ID, BaseSalaryFen: 5000000})
	if err != nil {
		t.Fatal(err)
	}
	err = svc.SubmitOffer(recB, offer.ID)
	if err == nil {
		t.Fatal("tenant B must not touch tenant A offer")
	}
	var ae *apperr.Error
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v, want apperr", err)
	}
	if ae.Code != "NOT_FOUND" {
		t.Fatalf("code = %s, want NOT_FOUND", ae.Code)
	}
}

func TestEventEmittedOnPublish(t *testing.T) {
	svc, _, bus := setup()
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	seen := 0
	bus.Subscribe("recruiting.job_published", func(_ context.Context, env events.Envelope) error {
		seen++
		return nil
	})
	_ = readyJob(t, svc, rec)
	if seen != 1 {
		t.Fatalf("published events = %d, want 1", seen)
	}
}
