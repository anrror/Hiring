package application

import (
	"context"
	"testing"
	"time"

	domain "github.com/anrror/Hiring/go/internal/audit/domain"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

func ctxFor(user, tenantID string, role auth.Role) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID(tenantID))
	return auth.With(ctx, auth.Principal{UserID: user, TenantID: tenant.ID(tenantID), Role: role})
}

func TestHashChainAndTenantScope(t *testing.T) {
	svc := NewService(NewMemoryRepo(), clock.Fixed{T: time.Unix(1000, 0)})
	ctx := context.Background()
	for i, action := range []string{"a", "b", "c"} {
		if err := svc.Record(ctx, "tnt_a", domain.ActorUser, "u1", action, "e", "1", map[string]any{"i": i}); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.Record(ctx, "tnt_b", domain.ActorUser, "u2", "x", "e", "2", nil); err != nil {
		t.Fatal(err)
	}
	adminA := ctxFor("a", "tnt_a", auth.RoleAdmin)
	rows, err := svc.List(adminA, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("tenant A rows = %d, want 3", len(rows))
	}
	for i := 1; i < len(rows); i++ {
		if rows[i].PrevHash != rows[i-1].Hash {
			t.Fatalf("broken chain at %d", i)
		}
	}
	adminB := ctxFor("b", "tnt_b", auth.RoleAdmin)
	rowsB, err := svc.List(adminB, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rowsB) != 1 || rowsB[0].Action != "x" {
		t.Fatalf("tenant B rows = %+v", rowsB)
	}
}

func TestListRequiresAuditOrAdmin(t *testing.T) {
	svc := NewService(NewMemoryRepo(), nil)
	rec := ctxFor("u", "tnt_a", auth.RoleRecruiter)
	if _, err := svc.List(rec, 10); err == nil {
		t.Fatal("recruiter must not read audit")
	}
	auditor := ctxFor("au", "tnt_a", auth.RoleAuditor)
	if _, err := svc.List(auditor, 10); err != nil {
		t.Fatalf("auditor should read: %v", err)
	}
}

func TestRecordValidatesInput(t *testing.T) {
	svc := NewService(NewMemoryRepo(), nil)
	if err := svc.Record(context.Background(), "", domain.ActorUser, "u", "a", "e", "1", nil); err == nil {
		t.Fatal("missing tenant must fail")
	}
	if err := svc.Record(context.Background(), "tnt_a", domain.ActorUser, "u", "", "e", "1", nil); err == nil {
		t.Fatal("missing action must fail")
	}
}
