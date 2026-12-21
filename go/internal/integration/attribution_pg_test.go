//go:build pgtest

package integration

import (
	"context"
	"testing"

	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
	recruitingapp "github.com/anrror/Hiring/go/internal/recruiting/application"
)

// TestAuditAttributionThroughPostgresOutbox verifies actor attribution survives
// the full durable path: HTTP-style principal -> aggregate event -> outbox row
// (metadata column, migration 0015) -> dispatcher -> audit chain.
func TestAuditAttributionThroughPostgresOutbox(t *testing.T) {
	ctx := context.Background()
	migrateAllForTest(t, ctx)
	appDB, err := postgres.Open(ctx, appDSNForTest())
	if err != nil {
		t.Fatal(err)
	}
	defer appDB.Close()
	dispDB, err := postgres.Open(ctx, "postgres://ios_outbox_dispatcher:disp_pw@127.0.0.1:55432/interviewos?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer dispDB.Close()
	sys := NewPostgresSystemDurable(appDB, dispDB, clock.System{}, false)
	// A unique tenant per run avoids append-only audit rows from earlier runs
	// interfering with the assertions.
	tenantID := "tnt_attr_" + idgen.New("a")[2:]
	ensureTenantForTest(t, ctx, tenantID)

	adm := ContextFor("admin-attr", tenantID, string(auth.RoleAdmin))
	human := ContextFor("human-attr", tenantID, string(auth.RoleRecruiter))
	machine := machineCtxFor("key_pgattr", tenantID, "jobs:write", "applications:write")

	job, err := sys.Recruiting.CreateJob(human, recruitingapp.CreateJobRequest{
		Title: "Attributed Job", Headcount: 1, JD: "JD", RubricID: "r",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Recruiting.CreateApplication(machine, recruitingapp.CreateApplicationRequest{
		JobID: job.ID, CandidateName: "Machine Candidate", Source: "api",
	}); err != nil {
		t.Fatal(err)
	}
	// Before draining, the actor metadata must be on the durable outbox rows.
	if err := sys.Outbox.Drain(ctx, 200); err != nil {
		t.Fatalf("drain: %v", err)
	}
	entries, err := sys.Audit.List(adm, 200)
	if err != nil {
		t.Fatalf("audit list: %v", err)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		switch e.Action {
		case "recruiting.job_created":
			seen["human"] = true
			if e.ActorType != "user" || e.ActorID != "human-attr" {
				t.Errorf("job actor = %s/%s", e.ActorType, e.ActorID)
			}
		case "recruiting.application_submitted":
			seen["machine"] = true
			if e.ActorType != "api_key" || e.ActorID != "key_pgattr" {
				t.Errorf("application actor = %s/%s, want api_key/key_pgattr", e.ActorType, e.ActorID)
			}
		}
	}
	if !seen["human"] || !seen["machine"] {
		t.Fatalf("missing attributed audits: %v", seen)
	}
}

func machineCtxFor(keyID, tenantID string, scopes ...string) context.Context {
	c := tenant.With(context.Background(), tenant.ID(tenantID))
	return auth.With(c, auth.Principal{
		UserID: "apikey:" + keyID, TenantID: tenant.ID(tenantID), Membership: keyID,
		Role: auth.RoleRecruiter, Machine: true, Scopes: scopes,
	})
}
