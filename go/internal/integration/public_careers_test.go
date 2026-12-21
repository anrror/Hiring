package integration

import (
	"context"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	recruitingapp "github.com/anrror/Hiring/go/internal/recruiting/application"
	tenantapp "github.com/anrror/Hiring/go/internal/tenant/application"
)

// TestPublicCareersThroughSystem verifies the composed system: a platform admin
// creates a tenant, a recruiter publishes a job, and the unauthenticated public
// careers surface lists only recruiting jobs and accepts a consent-gated
// application. The application event is attributed to the candidate and the
// consent row is stored.
func TestPublicCareersThroughSystem(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	plat := platformCtxIntegration()
	tn, err := sys.Tenants.Create(plat, tenantapp.CreateRequest{Slug: "acme-careers", Name: "Acme Careers", Region: "cn-east"})
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	rec := ContextFor("recruiter-1", tn.ID, string(auth.RoleRecruiter))
	adm := ContextFor("admin-1", tn.ID, string(auth.RoleAdmin))
	job, err := sys.Recruiting.CreateJob(rec, recruitingapp.CreateJobRequest{Title: "Platform Engineer", Headcount: 1, JD: "Build", RubricID: "rub_1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, fn := range []func() error{
		func() error { return sys.Recruiting.SubmitJob(rec, job.ID) },
		func() error { return sys.Recruiting.ApproveJob(adm, job.ID) },
		func() error { return sys.Recruiting.PublishJob(rec, job.ID) },
	} {
		if err := fn(); err != nil {
			t.Fatal(err)
		}
	}
	// Public index resolves by slug (unauthenticated context).
	view, err := sys.Recruiting.PublicCareers(context.Background(), "acme-careers", 10)
	if err != nil || len(view.Jobs) != 1 || view.Jobs[0].Title != "Platform Engineer" {
		t.Fatalf("public careers = %+v %v", view, err)
	}
	// Consent-gated apply succeeds once and is rejected as duplicate.
	res, err := sys.Recruiting.ApplyPublicJob(context.Background(), "acme-careers", job.ID, recruitingapp.PublicApplyRequest{
		Name: "Public Person", Email: "public@example.com", Consent: "granted", ResumeText: "cv",
	})
	if err != nil || res.ApplicationID == "" {
		t.Fatalf("apply: %+v %v", res, err)
	}
	if _, err := sys.Recruiting.ApplyPublicJob(context.Background(), "acme-careers", job.ID, recruitingapp.PublicApplyRequest{
		Name: "Public Person", Email: "public@example.com", Consent: "granted",
	}); err == nil {
		t.Fatal("duplicate public application succeeded")
	}
	// The application is visible in the tenant's audit chain, attributed to the
	// candidate, with the entity being the application (not the job).
	entries, err := sys.Audit.List(adm, 200)
	if err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, e := range entries {
		if e.Action == "recruiting.application_public_submitted" {
			seen = true
			if e.ActorType != "candidate" {
				t.Errorf("public application actor = %s/%s", e.ActorType, e.ActorID)
			}
			if e.EntityType != "recruiting" || e.EntityID != res.ApplicationID {
				t.Errorf("public application entity = %s/%s, want recruiting/%s", e.EntityType, e.EntityID, res.ApplicationID)
			}
		}
	}
	if !seen {
		t.Fatal("public application event not audited")
	}
}
