//go:build pgtest

package postgres

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	billingdomain "github.com/anrror/Hiring/go/internal/billing/domain"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

// platformAdminCtx builds a platform-admin context for control-plane use cases.
func platformAdminCtx(user string) context.Context {
	return auth.With(context.Background(), auth.Principal{UserID: user, PlatformAdmin: true, Role: auth.RoleAdmin})
}

// TestPlanCatalogAndActiveSubscriptionPostgres verifies migration 0021 on real
// PostgreSQL: the seeded catalog is readable through the pool, only SELECT is
// granted to ios_app, the partial unique index keeps one active subscription per
// tenant, and the period invoice index makes generation idempotent.
func TestPlanCatalogAndActiveSubscriptionPostgres(t *testing.T) {
	svc, _, store, db := setupBilling(t)
	ctx := context.Background()
	plat := platformAdminCtx("ops-1")
	// The catalog test needs a clean subscription state for tnt_bill: earlier
	// runs (and TestSubscriptionPersistence) may have left rows behind.
	if err := db.WithTenant(ctx, "tnt_bill", func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, "DELETE FROM subscriptions WHERE tenant_id=$1", "tnt_bill")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Catalog is seeded by the migration and readable.
	plans, err := store.ListPlans(ctx)
	if err != nil {
		t.Fatalf("list plans: %v", err)
	}
	if len(plans) != 7 {
		t.Fatalf("plans = %d, want 7", len(plans))
	}
	p, err := store.FindPlan(ctx, "plan-ai-business")
	if err != nil || p == nil {
		t.Fatalf("find plan: %v %v", p, err)
	}
	if p.Name != "AI Hiring OS · Business" || p.PriceFen != 9980000 || p.AIHours != 1000 || len(p.Features) == 0 {
		t.Fatalf("plan row = %+v", p)
	}
	// The application role cannot write the catalog (SELECT only).
	if _, err := db.Pool().Exec(ctx, "UPDATE plans SET name='hacked' WHERE id='plan-ai-team'"); err == nil {
		t.Fatal("ios_app modified the plan catalog")
	}
	// Unknown plan is rejected by the application.
	if _, err := svc.PlatformAssignSubscription(plat, "tnt_bill", "plan_nope", "annual"); err == nil {
		t.Fatal("unknown plan accepted")
	}
	// One active subscription per tenant, enforced by the partial unique index.
	first, err := svc.PlatformAssignSubscription(plat, "tnt_bill", "plan-ai-team", "annual")
	if err != nil {
		t.Fatalf("assign: %v", err)
	}
	// A direct second active insert violates the index (defence in depth).
	err = db.WithTenant(ctx, "tnt_bill", func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO subscriptions (id, tenant_id, plan_id, cycle, status, started_at, version, created_at)
			VALUES ($1,$2,$3,$4,'active',$5,1,$6)`, "sub_direct_"+t.Name(), "tnt_bill", "plan-ai-team", "annual", time.Now().UTC(), time.Now().UTC())
		return err
	})
	if err == nil || !pgadapter.IsUniqueViolation(err) {
		t.Fatalf("second active insert err = %v, want unique violation", err)
	}
	// Cancel frees the tenant; the cancelled row stays as history.
	if err := svc.PlatformCancelSubscription(plat, "tnt_bill", first.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PlatformAssignSubscription(plat, "tnt_bill", "plan-suite-team", "monthly"); err != nil {
		t.Fatalf("assign after cancel: %v", err)
	}
	// Period invoice: generated once, same period returns the existing row.
	// A unique period per run: the period invoice index is durable, so reusing
	// a fixed month would return the previous run's invoice (possibly paid).
	now := time.Now().UTC()
	start := now.AddDate(5, 0, 0).Truncate(time.Second).Add(time.Duration(now.Nanosecond()) * time.Nanosecond)
	end := start.AddDate(0, 1, 0)
	inv, err := svc.PlatformGenerateInvoice(plat, "tnt_bill", start, end)
	if err != nil {
		t.Fatalf("generate invoice: %v", err)
	}
	if inv.TotalFen() <= 0 {
		t.Fatalf("invoice total = %d", inv.TotalFen())
	}
	again, err := svc.PlatformGenerateInvoice(plat, "tnt_bill", start, end)
	if err != nil {
		t.Fatal(err)
	}
	if again.ID() != inv.ID() {
		t.Fatalf("period invoice changed id: %s vs %s", again.ID(), inv.ID())
	}
	// Tenants are isolated in billing reads.
	if _, err := store.FindInvoice(ctx, "tnt_bill_other", inv.ID()); err == nil {
		t.Fatal("other tenant read the invoice")
	}
	// Platform mark paid closes the invoice.
	if _, err := svc.PlatformMarkInvoicePaid(plat, "tnt_bill", inv.ID(), "REF-CAT-1"); err != nil {
		t.Fatalf("mark paid: %v", err)
	}
	if _, err := svc.PlatformMarkInvoicePaid(plat, "tnt_bill", inv.ID(), "REF-CAT-1"); err == nil {
		t.Fatal("double mark paid accepted")
	}
	var _ = billingdomain.InvoicePaid
	var _ = tenant.ID("")
	var _ = errors.Is
	_ = filepath.Separator
}
