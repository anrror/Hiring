package integration

import (
	"context"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
	"github.com/anrror/Hiring/go/internal/platform/outbox"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
	recruitingapp "github.com/anrror/Hiring/go/internal/recruiting/application"
)

// machineCtx builds an authenticated machine (API key) principal for a tenant.
func machineCtx(keyID, tenantID string, scopes ...string) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID(tenantID))
	return auth.With(ctx, auth.Principal{
		UserID: "apikey:" + keyID, TenantID: tenant.ID(tenantID), Membership: keyID,
		Role: auth.RoleRecruiter, Machine: true, Scopes: scopes,
	})
}

// TestAuditAttributesHumanAndMachineActors verifies that the audit chain
// records who performed an action, including machine (API key) principals,
// after the asynchronous outbox hop.
func TestAuditAttributesHumanAndMachineActors(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	human := ContextFor("recruiter-1", "tnt_a", string(auth.RoleRecruiter))
	machine := machineCtx("key_abc123", "tnt_a", "jobs:write", "applications:write")

	job, err := sys.Recruiting.CreateJob(human, recruitingapp.CreateJobRequest{
		Title: "Human Job", Headcount: 1, JD: "JD", RubricID: "r",
	})
	if err != nil {
		t.Fatal(err)
	}
	app, err := sys.Recruiting.CreateApplication(machine, recruitingapp.CreateApplicationRequest{
		JobID: job.ID, CandidateName: "Machine Applied", Source: "api",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = app

	adm := ContextFor("admin-1", "tnt_a", string(auth.RoleAdmin))
	entries, err := sys.Audit.List(adm, 200)
	if err != nil {
		t.Fatalf("audit list: %v", err)
	}
	byAction := map[string]int{}
	for i, e := range entries {
		byAction[e.Action] = i
		switch e.Action {
		case "recruiting.job_created":
			if e.ActorType != "user" || e.ActorID != "recruiter-1" {
				t.Errorf("job_created actor = %s/%s, want user/recruiter-1", e.ActorType, e.ActorID)
			}
		case "recruiting.application_submitted":
			if e.ActorType != "api_key" || e.ActorID != "key_abc123" {
				t.Errorf("application_submitted actor = %s/%s, want api_key/key_abc123", e.ActorType, e.ActorID)
			}
		}
	}
	if _, ok := byAction["recruiting.job_created"]; !ok {
		t.Fatal("job_created not audited")
	}
	if _, ok := byAction["recruiting.application_submitted"]; !ok {
		t.Fatal("application_submitted not audited")
	}
}

// TestOutboxPreservesActorMetadata verifies metadata survives persistence and
// delivery through the outbox (the asynchronous hop that loses the request ctx).
func TestOutboxPreservesActorMetadata(t *testing.T) {
	store := outbox.NewMemoryStore()
	var delivered events.Envelope
	p := outbox.NewPublisher(store, func(_ context.Context, env events.Envelope) error {
		delivered = env
		return nil
	}, false)
	if err := p.Publish(context.Background(), events.Envelope{
		TenantID: "tnt_a", Name: "test.attributed", Payload: map[string]any{"x": 1},
		Metadata: map[string]string{events.MetaActorType: "api_key", events.MetaActorID: "key_1"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := p.Drain(context.Background(), 10); err != nil {
		t.Fatal(err)
	}
	if delivered.Metadata[events.MetaActorType] != "api_key" || delivered.Metadata[events.MetaActorID] != "key_1" {
		t.Fatalf("metadata lost across outbox: %+v", delivered.Metadata)
	}
}

// TestAuditDefaultsSystemActorForUnattributedEvents keeps backwards behaviour
// for events published without actor metadata (internal/system jobs).
func TestAuditDefaultsSystemActorForUnattributedEvents(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	// Publish an envelope with no metadata directly to the bus.
	if err := sys.Bus.Publish(context.Background(), events.Envelope{
		TenantID: "tnt_a", Name: "system.tick", Payload: map[string]any{},
	}); err != nil {
		t.Fatal(err)
	}
	entries, err := sys.Audit.List(ContextFor("admin", "tnt_a", string(auth.RoleAdmin)), 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if e.Action == "system.tick" {
			found = true
			if e.ActorType != "system" {
				t.Fatalf("system tick actor_type = %s, want system", e.ActorType)
			}
		}
	}
	if !found {
		t.Fatal("system.tick not audited")
	}
}
