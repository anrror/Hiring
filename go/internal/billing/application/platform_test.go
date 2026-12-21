package application

import (
	"context"
	"testing"
	"time"

	domain "github.com/anrror/Hiring/go/internal/billing/domain"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

func platformAdminCtx() context.Context {
	return auth.With(context.Background(), auth.Principal{UserID: "platform-ops", PlatformAdmin: true})
}

func TestPlatformTenantUsageAndQuota(t *testing.T) {
	usage := NewMemoryUsage()
	svc := NewService(usage, clock.Fixed{T: time.Unix(1000, 0)})
	ctx := context.Background()
	for _, ev := range []domain.UsageEvent{
		{TenantID: "tnt_a", Metric: domain.MetricAIHours, Quantity: 1.5, IdempotencyKey: "p1", OccurredAt: time.Unix(900, 0)},
		{TenantID: "tnt_a", Metric: domain.MetricASRMinutes, Quantity: 90, IdempotencyKey: "p2", OccurredAt: time.Unix(900, 0)},
		{TenantID: "tnt_b", Metric: domain.MetricAIHours, Quantity: 7, IdempotencyKey: "p3", OccurredAt: time.Unix(900, 0)},
	} {
		if _, err := usage.Record(ctx, ev.TenantID, ev); err != nil {
			t.Fatal(err)
		}
	}
	plat := platformAdminCtx()
	view, err := svc.PlatformTenantUsage(plat, "tnt_a", time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if view.AIHours != 1.5 || view.ASRMin != 90 || view.TenantID != "tnt_a" {
		t.Fatalf("view: %+v", view)
	}
	if err := svc.PlatformSetTenantQuota(plat, "tnt_a", QuotaPolicy{IncludedHours: 1, Mode: "hard"}); err != nil {
		t.Fatal(err)
	}
	view2, err := svc.PlatformTenantUsage(plat, "tnt_a", time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if view2.Quota == nil || view2.Quota.Mode != "hard" || view2.Quota.IncludedHours != 1 {
		t.Fatalf("quota not visible: %+v", view2.Quota)
	}
	if err := svc.CheckQuota(ctx, "tnt_a"); err == nil {
		t.Fatal("hard quota should block")
	}
	// Tenant admin is not a platform admin.
	tenantAdmin := tenantAdminCtxFor("tnt_a")
	if _, err := svc.PlatformTenantUsage(tenantAdmin, "tnt_a", time.Time{}, time.Time{}); err == nil {
		t.Fatal("tenant admin read platform usage")
	}
	if err := svc.PlatformSetTenantQuota(tenantAdmin, "tnt_a", QuotaPolicy{IncludedHours: 100, Mode: "soft"}); err == nil {
		t.Fatal("tenant admin set quota via platform path")
	}
}

func TestPlatformQuotaValidation(t *testing.T) {
	svc := NewService(NewMemoryUsage(), clock.Fixed{T: time.Unix(1000, 0)})
	plat := platformAdminCtx()
	if err := svc.PlatformSetTenantQuota(plat, "tnt_a", QuotaPolicy{IncludedHours: 1, Mode: "weird"}); err == nil {
		t.Fatal("invalid mode accepted")
	}
	if err := svc.PlatformSetTenantQuota(plat, "tnt_a", QuotaPolicy{IncludedHours: -1, Mode: "hard"}); err == nil {
		t.Fatal("negative hours accepted")
	}
	if err := svc.PlatformSetTenantQuota(plat, "", QuotaPolicy{IncludedHours: 1, Mode: "hard"}); err == nil {
		t.Fatal("empty tenant accepted")
	}
}

func tenantAdminCtxFor(tenantID string) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID(tenantID))
	ctx = auth.With(ctx, auth.Principal{UserID: "a", TenantID: tenant.ID(tenantID), Role: auth.RoleAdmin})
	return ctx
}
