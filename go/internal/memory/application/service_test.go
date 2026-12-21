package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/memory/adapters/memory"
	domain "github.com/anrror/Hiring/go/internal/memory/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

func ctxForRole(role auth.Role) context.Context {
	ctx := auth.With(context.Background(), auth.Principal{UserID: "u1", TenantID: "tnt_a", Role: role})
	return tenant.With(ctx, "tnt_a")
}

func testService() *Service {
	return NewService(memory.NewStore(), clock.Fixed{T: time.Unix(1000, 0)})
}

// TestMemoryRoleMatrix verifies the Node parity role rules: admin/recruiter
// write and read; auditor reads; interviewer/observer read nothing; machine
// credentials fail closed.
func TestMemoryRoleMatrix(t *testing.T) {
	svc := testService()
	rec := ctxForRole(auth.RoleRecruiter)
	created, err := svc.Create(rec, CreateRequest{Kind: "evidence_rule", Title: "证据规则", Content: "没有原话证据不得给分。"})
	if err != nil {
		t.Fatalf("recruiter create: %v", err)
	}
	if _, err := svc.Create(ctxForRole(auth.RoleAdmin), CreateRequest{Kind: "note", Title: "A", Content: "B"}); err != nil {
		t.Fatalf("admin create: %v", err)
	}
	// auditor can read, not write.
	aud := ctxForRole(auth.RoleAuditor)
	if rows, err := svc.List(aud, 10); err != nil || len(rows) != 2 {
		t.Fatalf("auditor list = %d, %v", len(rows), err)
	}
	if _, err := svc.Create(aud, CreateRequest{Kind: "note", Title: "X", Content: "Y"}); err == nil {
		t.Fatal("auditor created memory")
	}
	if _, err := svc.Update(aud, created.ID, UpdateRequest{}); err == nil {
		t.Fatal("auditor updated memory")
	}
	for _, role := range []auth.Role{auth.RoleInterviewer, auth.RoleObserver} {
		if _, err := svc.List(ctxForRole(role), 10); err == nil {
			t.Fatalf("%s listed memory", role)
		}
	}
	machine := auth.With(context.Background(), auth.Principal{UserID: "apikey:k", TenantID: "tnt_a", Role: auth.RoleRecruiter, Machine: true})
	if _, err := svc.List(machine, 10); err == nil {
		t.Fatal("machine listed memory")
	}
	if _, err := svc.Create(machine, CreateRequest{Kind: "note", Title: "X", Content: "Y"}); err == nil {
		t.Fatal("machine created memory")
	}
}

// TestMemoryTenantIsolation verifies another tenant cannot read or update an
// entry, and that list/get are tenant-scoped.
func TestMemoryTenantIsolation(t *testing.T) {
	svc := testService()
	rec := ctxForRole(auth.RoleRecruiter)
	m, err := svc.Create(rec, CreateRequest{Kind: "note", Title: "A", Content: "B"})
	if err != nil {
		t.Fatal(err)
	}
	other := tenant.With(auth.With(context.Background(), auth.Principal{UserID: "u2", TenantID: "tnt_b", Role: auth.RoleAdmin}), "tnt_b")
	if _, err := svc.Get(other, m.ID); err == nil {
		t.Fatal("tenant B read tenant A memory")
	}
	if _, err := svc.Update(other, m.ID, UpdateRequest{}); err == nil {
		t.Fatal("tenant B updated tenant A memory")
	}
	if rows, _ := svc.List(other, 10); len(rows) != 0 {
		t.Fatalf("tenant B listed %d entries", len(rows))
	}
	// Get is 404, not forbidden, so the existence of another tenant's id is not revealed.
	var ae *apperr.Error
	if _, err := svc.Get(other, m.ID); !errors.As(err, &ae) || ae.HTTPStatus != 404 {
		t.Fatalf("cross-tenant get err = %v, want 404", err)
	}
}

// TestMemoryCreateUpdateAndUnknownKind verifies unknown kinds are rejected with
// 400 (not coerced), update can deactivate without resending text, and update of
// a missing id is 404.
func TestMemoryCreateUpdateAndUnknownKind(t *testing.T) {
	svc := testService()
	rec := ctxForRole(auth.RoleRecruiter)
	var ae *apperr.Error
	if _, err := svc.Create(rec, CreateRequest{Kind: "nonsense", Title: "T", Content: "C"}); !errors.As(err, &ae) || ae.Code != "VALIDATION" {
		t.Fatalf("unknown kind err = %v", err)
	}
	m, err := svc.Create(rec, CreateRequest{Kind: "decision_pattern", Title: "T", Content: "C"})
	if err != nil {
		t.Fatal(err)
	}
	inactive := false
	updated, err := svc.Update(rec, m.ID, UpdateRequest{Active: &inactive})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Active || updated.Title != "T" || updated.Content != "C" {
		t.Fatalf("deactivate result = %+v", updated)
	}
	if _, err := svc.Update(rec, "mem_missing", UpdateRequest{Active: &inactive}); !errors.As(err, &ae) || ae.Code != "NOT_FOUND" {
		t.Fatalf("missing update err = %v", err)
	}
	// Inactive entries are still listed (history/management) but excluded from
	// the prompt context read.
	rows, _ := svc.List(rec, 10)
	if len(rows) != 1 || rows[0].Active {
		t.Fatalf("list after deactivate = %+v", rows)
	}
	active, err := svc.ListActiveForTenant(context.Background(), "tnt_a", 20)
	if err != nil || len(active) != 0 {
		t.Fatalf("active context after deactivate = %v, %v", active, err)
	}
}

// TestMemoryEvents verifies create/update events reach the bus with actor
// attribution, and that a no-op update emits nothing.
func TestMemoryEvents(t *testing.T) {
	bus := events.NewMemoryBus()
	var names []string
	bus.Subscribe("*", func(_ context.Context, env events.Envelope) error {
		names = append(names, env.Name)
		if env.Metadata["actor_type"] != "user" || env.Metadata["actor_id"] != "u1" {
			t.Fatalf("event %s actor metadata = %v", env.Name, env.Metadata)
		}
		if env.TenantID != "tnt_a" {
			t.Fatalf("event tenant = %q", env.TenantID)
		}
		return nil
	})
	svc := testService().WithEventBus(bus)
	rec := ctxForRole(auth.RoleRecruiter)
	m, err := svc.Create(rec, CreateRequest{Kind: "note", Title: "T", Content: "C"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = svc.Update(rec, m.ID, UpdateRequest{})
	inactive := false
	if _, err := svc.Update(rec, m.ID, UpdateRequest{Active: &inactive}); err != nil {
		t.Fatal(err)
	}
	if len(names) != 2 || names[0] != "hiring_memory.created" || names[1] != "hiring_memory.updated" {
		t.Fatalf("events = %v, want created then one updated", names)
	}
}

// TestMemoryPublishFailureFailsUseCase verifies a failing bus aborts the use
// case instead of returning success whose event was lost.
func TestMemoryPublishFailureFailsUseCase(t *testing.T) {
	bus := events.NewMemoryBus()
	bus.Subscribe("*", func(context.Context, events.Envelope) error { return context.Canceled })
	svc := testService().WithEventBus(bus)
	if _, err := svc.Create(ctxForRole(auth.RoleRecruiter), CreateRequest{Kind: "note", Title: "T", Content: "C"}); err == nil {
		t.Fatal("create succeeded although publish failed")
	}
}

var _ = domain.KindNote
