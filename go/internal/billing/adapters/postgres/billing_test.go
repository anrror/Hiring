//go:build pgtest

package postgres

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	billingapp "github.com/anrror/Hiring/go/internal/billing/application"
	billingdomain "github.com/anrror/Hiring/go/internal/billing/domain"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

const (
	billingAppDSN = "postgres://ios_app:app_pw@127.0.0.1:55432/interviewos?sslmode=disable"
	billingMigDSN = "postgres://ios_migrator:mig_pw@127.0.0.1:55432/interviewos?sslmode=disable"
)

func setupBilling(t *testing.T) (*billingapp.Service, *UsageStore, *Store, *pgadapter.DB) {
	t.Helper()
	ctx := context.Background()
	files, err := filepath.Glob("../../../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := pgadapter.Migrate(ctx, billingMigDSN, files...); err != nil {
		t.Fatal(err)
	}
	ensureTenant(t, ctx, "tnt_bill")
	db, err := pgadapter.Open(ctx, billingAppDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	usage := NewUsageStore(db)
	store := NewStore(db)
	svc := billingapp.NewPersistentService(usage, store, clock.System{})
	t.Cleanup(func() {
		// Cleanup needs DELETE on the append-only money tables, which ios_app
		// deliberately does not have; the migrator role removes the test rows.
		mig, err := pgadapter.Open(ctx, billingMigDSN)
		if err != nil {
			return
		}
		defer mig.Close()
		_ = mig.WithTenant(ctx, "tnt_bill", func(ctx context.Context, q pgadapter.Querier) error {
			// payments reference invoices and refunds reference payments; clear
			// the money trail before the invoices it hangs off.
			for _, table := range []string{"ledger_entries", "refunds", "payments"} {
				if _, err := q.Exec(ctx, "DELETE FROM "+table+" WHERE tenant_id=$1", "tnt_bill"); err != nil {
					return err
				}
			}
			_, err := q.Exec(ctx, "DELETE FROM invoices WHERE tenant_id=$1", "tnt_bill")
			return err
		})
	})
	return svc, usage, store, db
}

func ensureTenant(t *testing.T, ctx context.Context, tenant string) {
	t.Helper()
	mig, err := pgadapter.Open(ctx, billingMigDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer mig.Close()
	err = mig.WithTenant(ctx, tenant, func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ($1,$1,$1,'active','pooled','cn-east') ON CONFLICT (id) DO NOTHING`, tenant)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func adminCtx(tenantID string) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID(tenantID))
	return auth.With(ctx, auth.Principal{UserID: "u-admin", TenantID: tenant.ID(tenantID), Role: auth.RoleAdmin})
}

// TestBillingPersistentFlow covers durable usage idempotency, quota policy,
// invoice creation with overage, payment confirmation and invoice reload.
func TestBillingPersistentFlow(t *testing.T) {
	svc, usage, store, db := setupBilling(t)
	ctx := context.Background()
	admin := adminCtx("tnt_bill")

	// Clean previous usage events for deterministic sums.
	if err := db.WithTenant(ctx, "tnt_bill", func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, "DELETE FROM usage_events WHERE tenant_id=$1", "tnt_bill")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Usage idempotency.
	ev := billingdomain.UsageEvent{TenantID: "tnt_bill", Metric: billingdomain.MetricAIHours, Quantity: 1.5,
		Unit: "hour", IdempotencyKey: "idem-" + t.Name(), OccurredAt: time.Now().UTC().Add(-time.Minute)}
	first, err := usage.Record(ctx, "tnt_bill", ev)
	if err != nil || !first {
		t.Fatalf("first record: %v %v", first, err)
	}
	second, err := usage.Record(ctx, "tnt_bill", ev)
	if err != nil {
		t.Fatal(err)
	}
	if second {
		t.Fatal("duplicate idempotency key was recorded")
	}
	total, err := usage.Sum(ctx, "tnt_bill", billingdomain.MetricAIHours, time.Time{}, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if total != 1.5 {
		t.Fatalf("usage sum = %v, want 1.5", total)
	}
	// Tenant isolation: other tenant sees nothing.
	other, err := usage.Sum(ctx, "tnt_bill_b", billingdomain.MetricAIHours, time.Time{}, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if other != 0 {
		t.Fatalf("other tenant saw usage %v", other)
	}

	// Quota policy.
	if err := svc.SetQuota(admin, billingapp.QuotaPolicy{IncludedHours: 1, Mode: "hard"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckQuota(ctx, "tnt_bill"); err == nil {
		t.Fatal("hard quota should block at 1.5h used of 1h included")
	}
	policy, err := store.GetQuotaPolicy(ctx, "tnt_bill")
	if err != nil || policy == nil || policy.Mode != "hard" || policy.IncludedHours != 1 {
		t.Fatalf("quota policy reload: %+v err=%v", policy, err)
	}

	// Invoice + payment.
	now := time.Now().UTC()
	inv, err := svc.CreateInvoice(admin, now.Add(-30*24*time.Hour), now, 100000, 1, 12000)
	if err != nil {
		t.Fatal(err)
	}
	intent, err := svc.CreatePaymentIntent(admin, inv.ID(), "bank_transfer")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ConfirmPayment(admin, intent.ID(), "REF-PG-1"); err != nil {
		t.Fatal(err)
	}
	paid, err := store.FindInvoice(ctx, "tnt_bill", inv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if paid.Status() != billingdomain.InvoicePaid {
		t.Fatalf("invoice status = %s, want paid", paid.Status())
	}
	if paid.PaymentRef() != "REF-PG-1" || paid.PaidAt() == nil {
		t.Fatalf("payment fields not persisted: ref=%q paidAt=%v", paid.PaymentRef(), paid.PaidAt())
	}
	reloadedIntent, err := store.FindPaymentIntent(ctx, "tnt_bill", intent.ID())
	if err != nil {
		t.Fatal(err)
	}
	if reloadedIntent.Status() != "confirmed" {
		t.Fatalf("intent status = %s", reloadedIntent.Status())
	}
	// Invoices are tenant-isolated.
	if _, err := store.FindInvoice(ctx, "tnt_bill_b", inv.ID()); err == nil {
		t.Fatal("other tenant read invoice")
	}
}

// TestSubscriptionPersistence covers create, list, cancel and reload.
func TestSubscriptionPersistence(t *testing.T) {
	svc, _, store, db := setupBilling(t)
	ctx := context.Background()
	admin := adminCtx("tnt_bill")
	if err := db.WithTenant(ctx, "tnt_bill", func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, "DELETE FROM subscriptions WHERE tenant_id=$1", "tnt_bill")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sub, err := svc.CreateSubscription(admin, "plan-ai-business", "annual")
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.FindSubscription(ctx, "tnt_bill", sub.ID())
	if err != nil || got.PlanID() != "plan-ai-business" || got.Cycle() != "annual" || got.Status() != "active" {
		t.Fatalf("subscription reload: %+v err=%v", got, err)
	}
	if err := svc.CancelSubscription(admin, sub.ID()); err != nil {
		t.Fatal(err)
	}
	cancelled, err := store.FindSubscription(ctx, "tnt_bill", sub.ID())
	if err != nil || cancelled.Status() != "cancelled" || cancelled.CancelledAt() == nil {
		t.Fatalf("cancelled reload: %+v err=%v", cancelled, err)
	}
	list, err := store.ListSubscriptions(ctx, "tnt_bill")
	if err != nil || len(list) == 0 {
		t.Fatalf("list subscriptions: %v %v", list, err)
	}
	for _, s := range list {
		if s.TenantID() != "tnt_bill" {
			t.Fatalf("cross-tenant subscription in list: %s", s.TenantID())
		}
	}
	// A recruiter cannot manage billing.
	recCtx := tenant.With(context.Background(), tenant.ID("tnt_bill"))
	recCtx = auth.With(recCtx, auth.Principal{UserID: "u-rec", TenantID: "tnt_bill", Role: auth.RoleRecruiter})
	if _, err := svc.CreateSubscription(recCtx, "plan-ai-business", "monthly"); err == nil {
		t.Fatal("recruiter created subscription")
	}
}

// TestBillingServiceRecordsMultipleUsageEvents verifies that RecordUsage through the
// service works for more than one distinct event. usage_events.id is a PRIMARY KEY
// with no default, so the service must assign it.
func TestBillingServiceRecordsMultipleUsageEvents(t *testing.T) {
	svc, usage, _, db := setupBilling(t)
	ctx := context.Background()
	if err := db.WithTenant(ctx, "tnt_bill", func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, "DELETE FROM usage_events WHERE tenant_id=$1", "tnt_bill")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	first, err := svc.AddUsageFromMinutes(ctx, "tnt_bill", "int_1", 30, "svc-multi-1")
	if err != nil || !first {
		t.Fatalf("first: %v %v", first, err)
	}
	second, err := svc.AddUsageFromMinutes(ctx, "tnt_bill", "int_2", 60, "svc-multi-2")
	if err != nil {
		t.Fatalf("second usage event failed: %v", err)
	}
	if !second {
		t.Fatal("second event was deduplicated")
	}
	// A repeated idempotency key is a no-op.
	again, err := svc.AddUsageFromMinutes(ctx, "tnt_bill", "int_2", 60, "svc-multi-2")
	if err != nil || again {
		t.Fatalf("duplicate: %v %v", again, err)
	}
	total, err := usage.Sum(ctx, "tnt_bill", billingdomain.MetricAIHours, time.Time{}, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if total != 1.5 {
		t.Fatalf("sum = %v, want 1.5", total)
	}
}
