package application

import (
	"context"
	"errors"
	"testing"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	domain "github.com/anrror/Hiring/go/internal/recruiting/domain"
)

func publishedJob(t *testing.T, svc *Service) (string, *JobView) {
	t.Helper()
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	adm := ctxFor("a1", "tnt_a", auth.RoleAdmin)
	j, err := svc.CreateJob(rec, CreateJobRequest{Title: "Job", Headcount: 1, JD: "JD", RubricID: "rub_1"})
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
	return j.ID, j
}

func TestJobPauseResumeCloseAndApplyGuard(t *testing.T) {
	svc, _, _ := setup()
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	jobID, _ := publishedJob(t, svc)
	// A published job accepts applications.
	if _, err := svc.CreateApplication(rec, CreateApplicationRequest{JobID: jobID, CandidateName: "A", Source: "careers"}); err != nil {
		t.Fatalf("apply to published job: %v", err)
	}
	// Pause: no new applications while paused.
	if err := svc.PauseJob(rec, jobID); err != nil {
		t.Fatalf("pause: %v", err)
	}
	_, err := svc.CreateApplication(rec, CreateApplicationRequest{JobID: jobID, CandidateName: "B", Source: "careers"})
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != "CONFLICT" {
		t.Fatalf("apply to paused job err = %v, want CONFLICT", err)
	}
	// Pausing again is an illegal transition.
	if err := svc.PauseJob(rec, jobID); !errors.As(err, &ae) || ae.Code != "CONFLICT" {
		t.Fatalf("double pause err = %v", err)
	}
	// Resume: applications accepted again.
	if err := svc.ResumeJob(rec, jobID); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if _, err := svc.CreateApplication(rec, CreateApplicationRequest{JobID: jobID, CandidateName: "C", Source: "careers"}); err != nil {
		t.Fatalf("apply after resume: %v", err)
	}
	// Close: terminal; no new applications and cannot resume.
	if err := svc.CloseJob(rec, jobID); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := svc.CreateApplication(rec, CreateApplicationRequest{JobID: jobID, CandidateName: "D", Source: "careers"}); err == nil {
		t.Fatal("apply to closed job accepted")
	}
	if err := svc.ResumeJob(rec, jobID); err == nil {
		t.Fatal("closed job resumed")
	}
}

func TestJobLifecycleRequiresRecruiterOrAdmin(t *testing.T) {
	svc, _, _ := setup()
	jobID, _ := publishedJob(t, svc)
	interviewer := ctxFor("i1", "tnt_a", auth.RoleInterviewer)
	for _, fn := range []func() error{
		func() error { return svc.PauseJob(interviewer, jobID) },
		func() error { return svc.ResumeJob(interviewer, jobID) },
		func() error { return svc.CloseJob(interviewer, jobID) },
	} {
		if err := fn(); err == nil {
			t.Fatal("interviewer changed job lifecycle")
		}
	}
	// Unknown job is NOT_FOUND, not a silent success.
	if err := svc.CloseJob(ctxFor("u1", "tnt_a", auth.RoleRecruiter), "job_missing"); err == nil {
		t.Fatal("closing missing job succeeded")
	}
}

func TestJobLifecycleIsTenantScoped(t *testing.T) {
	svc, _, _ := setup()
	jobID, _ := publishedJob(t, svc)
	other := ctxFor("u2", "tnt_b", auth.RoleRecruiter)
	if err := svc.CloseJob(other, jobID); err == nil {
		t.Fatal("tenant B closed tenant A job")
	}
	if err := svc.PauseJob(other, jobID); err == nil {
		t.Fatal("tenant B paused tenant A job")
	}
}

func TestOfferWithdrawAndUpdate(t *testing.T) {
	svc, _, _ := setup()
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	adm := ctxFor("a1", "tnt_a", auth.RoleAdmin)
	jobID, _ := publishedJob(t, svc)
	app, err := svc.CreateApplication(rec, CreateApplicationRequest{JobID: jobID, CandidateName: "A", Source: "careers"})
	if err != nil {
		t.Fatal(err)
	}
	moveTo(t, svc, rec, app.ID, "screening")
	moveTo(t, svc, rec, app.ID, "interview")
	moveTo(t, svc, rec, app.ID, "offer")
	offer, err := svc.CreateOffer(rec, CreateOfferRequest{ApplicationID: app.ID, BaseSalaryFen: 5000000, BonusMonths: 1})
	if err != nil {
		t.Fatal(err)
	}
	// Update in draft works.
	if err := svc.UpdateOffer(rec, offer.ID, UpdateOfferRequest{BaseSalaryFen: 6000000, BonusMonths: 2}); err != nil {
		t.Fatalf("update draft offer: %v", err)
	}
	// After submit, update is rejected (must withdraw/re-submit).
	if err := svc.SubmitOffer(rec, offer.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.UpdateOffer(rec, offer.ID, UpdateOfferRequest{BaseSalaryFen: 7000000}); err == nil {
		t.Fatal("submitted offer updated")
	}
	// A pending offer can be withdrawn.
	if err := svc.WithdrawOffer(rec, offer.ID); err != nil {
		t.Fatalf("withdraw pending offer: %v", err)
	}
	// Withdrawn offers are not accepted.
	if err := svc.AcceptOffer(rec, offer.ID); err == nil {
		t.Fatal("withdrawn offer accepted")
	}
	_ = adm
}

// moveTo advances an application through the pipeline.
func moveTo(t *testing.T, svc *Service, ctx context.Context, appID, stage string) {
	t.Helper()
	if _, err := svc.MoveApplication(ctx, appID, domain.Stage(stage)); err != nil {
		t.Fatalf("move to %s: %v", stage, err)
	}
}
