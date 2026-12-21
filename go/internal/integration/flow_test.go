package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	evidenceapp "github.com/anrror/Hiring/go/internal/evidence/application"
	interviewapp "github.com/anrror/Hiring/go/internal/interview/application"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
	recruitingapp "github.com/anrror/Hiring/go/internal/recruiting/application"
	recruitingdomain "github.com/anrror/Hiring/go/internal/recruiting/domain"
)

func recCtx(user, tenantID string) context.Context {
	return ContextFor(user, tenantID, string(auth.RoleRecruiter))
}

func adminCtx(user, tenantID string) context.Context {
	return ContextFor(user, tenantID, string(auth.RoleAdmin))
}

func TestCrossContextEndToEndFlow(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	rubID := seedStandardRubric(t, sys, "tnt_a")
	rec := recCtx("u1", "tnt_a")
	adm := adminCtx("a1", "tnt_a")

	// Recruiting: job -> approval -> publish -> application.
	job, err := sys.Recruiting.CreateJob(rec, recruitingappReq("Backend", "rub_1"))
	if err != nil {
		t.Fatal(err)
	}
	if err := sys.Recruiting.SubmitJob(rec, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := sys.Recruiting.ApproveJob(adm, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := sys.Recruiting.PublishJob(rec, job.ID); err != nil {
		t.Fatal(err)
	}
	app, err := sys.Recruiting.CreateApplication(rec, recruitingAppReq2(job.ID, "Alice"))
	if err != nil {
		t.Fatal(err)
	}

	// Interview: create session for the application's candidate.
	sess, err := sys.Interview.CreateSession(rec, interviewReq(app.CandidateID, job.ID))
	if err != nil {
		t.Fatal(err)
	}
	// Consent -> evaluation draft -> human review -> submit.
	sess, err = sys.Interview.GrantConsent(rec, sess.ID, []string{"recording", "transcribe", "ai_evaluate"}, "v1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Evidence.CreateDraft(rec, evidenceReq(sess.ID, rubID)); err != nil {
		t.Fatal(err)
	}

	// Audit: cross-context events were appended to the tenant chain.
	entries, err := sys.Audit.List(adm, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("expected audit entries from domain events")
	}
}

func TestCrossTenantBlockedAcrossContexts(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	recA := recCtx("u1", "tnt_a")
	recB := recCtx("u2", "tnt_b")
	admB := adminCtx("a2", "tnt_b")

	job, err := sys.Recruiting.CreateJob(recA, recruitingappReq("Backend", "rub_1"))
	if err != nil {
		t.Fatal(err)
	}
	// Tenant B admin cannot approve tenant A's job (not found).
	if err := sys.Recruiting.ApproveJob(admB, job.ID); err == nil {
		t.Fatal("tenant B must not approve tenant A job")
	}
	// Tenant B cannot list tenant A's audit entries.
	entries, err := sys.Audit.List(admB, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("tenant B sees %d audit entries, want 0", len(entries))
	}
	sess, err := sys.Interview.CreateSession(recA, interviewReq("cand_1", job.ID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Interview.GrantConsent(recB, sess.ID, []string{"recording"}, "v1"); err == nil {
		t.Fatal("tenant B must not consent tenant A session")
	}
}

func TestConsentWithdrawnRecorded(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	rec := recCtx("u1", "tnt_a")
	sess, err := sys.Interview.CreateSession(rec, interviewReq("c1", "job_1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Interview.GrantConsent(rec, sess.ID, []string{"recording"}, "v1"); err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Interview.WithdrawConsent(rec, sess.ID); err != nil {
		t.Fatal(err)
	}
	entries, err := sys.Audit.List(adminCtx("a1", "tnt_a"), 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if e.Action == "interview.consent_withdrawn" {
			found = true
		}
	}
	if !found {
		t.Fatal("consent withdrawal was not audited")
	}
}

func TestOfferAcceptanceHiresApplication(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	rec := recCtx("u1", "tnt_a")
	adm := adminCtx("a1", "tnt_a")
	job, err := sys.Recruiting.CreateJob(rec, recruitingappReq("Backend", "rub_1"))
	if err != nil {
		t.Fatal(err)
	}
	_ = sys.Recruiting.SubmitJob(rec, job.ID)
	_ = sys.Recruiting.ApproveJob(adm, job.ID)
	_ = sys.Recruiting.PublishJob(rec, job.ID)
	app, err := sys.Recruiting.CreateApplication(rec, recruitingAppReq2(job.ID, "Bob"))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = sys.Recruiting.MoveApplication(rec, app.ID, recruitingdomain.StageScreening)
	_, _ = sys.Recruiting.MoveApplication(rec, app.ID, recruitingdomain.StageInterview)
	_, _ = sys.Recruiting.MoveApplication(rec, app.ID, recruitingdomain.StageOffer)
	offer, err := sys.Recruiting.CreateOffer(rec, recruitingOfferReq(app.ID))
	if err != nil {
		t.Fatal(err)
	}
	_ = sys.Recruiting.SubmitOffer(rec, offer.ID)
	_ = sys.Recruiting.ApproveOffer(adm, offer.ID)
	_ = sys.Recruiting.SendOffer(rec, offer.ID)
	if err := sys.Recruiting.AcceptOffer(rec, offer.ID); err != nil {
		t.Fatalf("accept offer: %v", err)
	}
	// The acceptance reaction must move the application to hired.
	updated, err := sys.Recruiting.GetApplicationForTest(rec, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Stage != "hired" {
		t.Fatalf("application stage = %s, want hired", updated.Stage)
	}
}

func TestPlatformAdminCannotUseTenantUseCase(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	ctx := tenant.With(context.Background(), tenant.ID("tnt_a"))
	ctx = auth.With(ctx, auth.Principal{UserID: "p1", TenantID: "tnt_a", Role: auth.RoleAdmin, PlatformAdmin: true})
	_, err := sys.Interview.CreateSession(ctx, interviewReq("c1", "job_1"))
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != "FORBIDDEN" {
		t.Fatalf("err = %v, want FORBIDDEN", err)
	}
}

// The helpers below avoid importing application packages in the test file to
// keep the assertions focused on behavior; they construct the request types by
// fully qualified names through aliases defined in helpers_test.go.

func recruitingappReq(title, rubric string) recruitingCreateJobRequest {
	return recruitingCreateJobRequest{Title: title, Headcount: 1, JD: "JD", RubricID: rubric, Requirements: []string{"Go"}}
}

func recruitingAppReq2(jobID, name string) recruitingCreateApplicationRequest {
	return recruitingCreateApplicationRequest{JobID: jobID, CandidateName: name, Source: "careers"}
}

func recruitingOfferReq(appID string) recruitingCreateOfferRequest {
	return recruitingCreateOfferRequest{ApplicationID: appID, BaseSalaryFen: 5000000, BonusMonths: 1}
}

func evidenceReq(sessionID, rubricID string) evidenceCreateDraftRequest {
	return evidenceCreateDraftRequest{SessionID: sessionID, RubricID: rubricID, RubricVersion: 1, CompetencyIDs: []string{"c1"}}
}

func interviewReq(candidateID, jobID string) interviewCreateSessionRequest {
	return interviewCreateSessionRequest{CandidateID: candidateID, JobID: jobID, Title: "Interview", RubricID: "seed_rubric_id"}
}

// Aliases keep the flow test readable without qualifying every struct literal.
type (
	recruitingCreateJobRequest         = recruitingapp.CreateJobRequest
	recruitingCreateApplicationRequest = recruitingapp.CreateApplicationRequest
	recruitingCreateOfferRequest       = recruitingapp.CreateOfferRequest
	evidenceCreateDraftRequest         = evidenceapp.CreateDraftRequest
	interviewCreateSessionRequest      = interviewapp.CreateSessionRequest
)
