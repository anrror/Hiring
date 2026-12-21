//go:build pgtest

package integration

import (
	"context"
	"testing"

	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
	recruitingapp "github.com/anrror/Hiring/go/internal/recruiting/application"
	recruitingdomain "github.com/anrror/Hiring/go/internal/recruiting/domain"
)

// TestPostgresComposedFlow runs the same end-to-end flow via the composition
// root NewPostgresSystem, verifying the PG repositories, audit chain and
// cross-context reactions through the public application API.
func TestPostgresComposedFlow(t *testing.T) {
	ctx := context.Background()
	migrateAllForTest(t, ctx)
	db, err := postgres.Open(ctx, appDSNForTest())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sys := NewPostgresSystem(db, clock.System{})

	rec := ContextFor("pg2-rec", "tnt_a", string(auth.RoleRecruiter))
	adm := ContextFor("pg2-adm", "tnt_a", string(auth.RoleAdmin))

	job, err := sys.Recruiting.CreateJob(rec, recruitingapp.CreateJobRequest{Title: "Composed PG Job", Headcount: 1, JD: "JD", RubricID: "rub_pg", Requirements: []string{"Go"}})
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
	app, err := sys.Recruiting.CreateApplication(rec, recruitingapp.CreateApplicationRequest{JobID: job.ID, CandidateName: "Composed Alice", Source: "careers"})
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range []string{"screening", "interview", "offer"} {
		if _, err := sys.Recruiting.MoveApplication(rec, app.ID, recruitingdomain.Stage(stage)); err != nil {
			t.Fatalf("move %s: %v", stage, err)
		}
	}
	offer, err := sys.Recruiting.CreateOffer(rec, recruitingapp.CreateOfferRequest{ApplicationID: app.ID, BaseSalaryFen: 5000000, BonusMonths: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := sys.Recruiting.SubmitOffer(rec, offer.ID); err != nil {
		t.Fatal(err)
	}
	if err := sys.Recruiting.ApproveOffer(adm, offer.ID); err != nil {
		t.Fatal(err)
	}
	if err := sys.Recruiting.SendOffer(rec, offer.ID); err != nil {
		t.Fatal(err)
	}
	if err := sys.Recruiting.AcceptOffer(rec, offer.ID); err != nil {
		t.Fatal(err)
	}
	got, err := sys.Recruiting.GetApplicationForTest(rec, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Stage != "hired" {
		t.Fatalf("application stage = %s, want hired", got.Stage)
	}

	// The audit chain (PostgreSQL-backed) must contain the flow's events.
	rows, err := sys.Audit.List(adm, 200)
	if err != nil {
		t.Fatalf("audit list: %v", err)
	}
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.Action] = true
		if row.TenantID != "tnt_a" {
			t.Fatalf("audit row tenant = %q", row.TenantID)
		}
	}
	if !seen["recruiting.job_published"] || !seen["recruiting.offer_accepted"] {
		t.Fatalf("missing expected audit actions; seen=%v", seen)
	}
}
