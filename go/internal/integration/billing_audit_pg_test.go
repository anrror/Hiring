//go:build pgtest

package integration

import (
	"context"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
)

// TestBillingEventsPersistAndAuditOnPostgres verifies on the durable system:
// billing domain events are written to the transactional outbox and (after the
// dispatcher drains) land in the tenant's PostgreSQL audit chain with the
// acting admin, alongside the persisted invoice state.
func TestBillingEventsPersistAndAuditOnPostgres(t *testing.T) {
	ctx := context.Background()
	migrateAllForTest(t, ctx)
	appDB, err := postgres.Open(ctx, appDSNForTest())
	if err != nil {
		t.Fatal(err)
	}
	defer appDB.Close()
	dispDB, err := postgres.Open(ctx, dispatcherDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer dispDB.Close()
	tenantID := "tnt_bill_audit_" + idgenSuffix()
	ensureTenantForTest(t, ctx, tenantID)
	sys := NewPostgresSystemDurable(appDB, dispDB, clock.System{}, false)
	adm := ContextFor("pg-billing-adm", tenantID, string(auth.RoleAdmin))

	// Subscription assignment is platform-managed; use the platform context.
	plat := auth.With(context.Background(), auth.Principal{UserID: "pg-platform-ops", PlatformAdmin: true})
	if _, err := sys.Billing.PlatformAssignSubscription(plat, tenantID, "plan-ai-team", "annual"); err != nil {
		t.Fatalf("assign subscription: %v", err)
	}
	start := time.Now().UTC().AddDate(1, 0, 0)
	end := start.AddDate(0, 1, 0)
	inv, err := sys.Billing.PlatformGenerateInvoice(plat, tenantID, start, end)
	if err != nil {
		t.Fatalf("generate invoice: %v", err)
	}
	// The invoice is persisted (tenant-scoped read).
	found, err := sys.Billing.PlatformGetInvoice(plat, tenantID, inv.ID())
	if err != nil || found.ID != inv.ID() {
		t.Fatalf("invoice reload: %+v %v", found, err)
	}
	// Drain the transactional outbox into the downstream bus (audit consumer).
	if err := sys.Outbox.Drain(ctx, 200); err != nil {
		t.Fatalf("drain: %v", err)
	}
	entries, err := sys.Audit.List(adm, 200)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if e.Action == "billing.subscription_created" {
			seen[e.Action] = true
			if e.ActorType != "user" || e.ActorID != "pg-platform-ops" {
				t.Errorf("subscription actor = %s/%s", e.ActorType, e.ActorID)
			}
			if e.EntityType != "billing" {
				t.Errorf("subscription entity type = %s", e.EntityType)
			}
		}
		if e.Action == "billing.invoice_created" {
			seen[e.Action] = true
			if e.ActorType != "user" || e.ActorID != "pg-platform-ops" {
				t.Errorf("invoice actor = %s/%s", e.ActorType, e.ActorID)
			}
		}
	}
	if !seen["billing.subscription_created"] || !seen["billing.invoice_created"] {
		t.Fatalf("audit chain missing billing events: %v (entries: %v)", seen, len(entries))
	}
	// The platform action audit chain is append-only and tenant-scoped; another
	// tenant must not see these rows.
	other := ContextFor("pg-other-auditor", "tnt_bill_audit_other", string(auth.RoleAuditor))
	others, err := sys.Audit.List(other, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(others) != 0 {
		t.Fatalf("other tenant saw %d audit rows", len(others))
	}
}
