package integration

import (
	"context"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
	tenantapp "github.com/anrror/Hiring/go/internal/tenant/application"
)

// TestTenantAuditShowsPlatformActorInMemorySystem verifies the in-memory
// composition records tenant lifecycle actions in the tenant's audit chain and
// that the tenant's auditor can read them with the platform actor attribution.
func TestTenantAuditShowsPlatformActorInMemorySystem(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	plat := auth.With(context.Background(), auth.Principal{UserID: "ops-1", PlatformAdmin: true})
	v, err := sys.Tenants.Create(plat, tenantapp.CreateRequest{Slug: "audit-mem", Name: "Audit Mem", Region: "cn-east"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Tenants.Suspend(plat, v.ID); err != nil {
		t.Fatal(err)
	}
	reader := tenant.With(context.Background(), tenant.ID(v.ID))
	reader = auth.With(reader, auth.Principal{UserID: "auditor", TenantID: tenant.ID(v.ID), Role: auth.RoleAuditor})
	entries, err := sys.Audit.List(reader, 50)
	if err != nil {
		t.Fatalf("audit list: %v", err)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		seen[e.Action] = true
		if e.Action == "platform.tenant_created" || e.Action == "platform.tenant_suspended" {
			if e.ActorType != "user" || e.ActorID != "ops-1" {
				t.Errorf("%s actor = %s/%s", e.Action, e.ActorType, e.ActorID)
			}
			if e.Metadata["actor_scope"] != "platform" {
				t.Errorf("%s actor_scope = %v", e.Action, e.Metadata["actor_scope"])
			}
		}
	}
	if !seen["platform.tenant_created"] || !seen["platform.tenant_suspended"] {
		t.Fatalf("missing tenant audit actions; seen=%v", seen)
	}
	// Tenant B must not see tenant A's platform audit entries.
	other := tenant.With(context.Background(), tenant.ID("tnt_other"))
	other = auth.With(other, auth.Principal{UserID: "auditor-b", TenantID: "tnt_other", Role: auth.RoleAuditor})
	rows, err := sys.Audit.List(other, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range rows {
		if e.TenantID == v.ID {
			t.Fatalf("cross-tenant audit leak: %s", e.TenantID)
		}
	}
}
