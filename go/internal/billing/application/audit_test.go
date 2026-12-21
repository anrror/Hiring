package application

import (
	"context"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/clock"
)

type quotaAuditRecorder struct {
	calls int
	hours float64
	mode  string
	actor string
}

func (r *quotaAuditRecorder) RecordQuotaChange(_ context.Context, tenantID, actorID string, includedHours float64, mode string) error {
	r.calls++
	r.hours = includedHours
	r.mode = mode
	r.actor = actorID
	return nil
}

func TestPlatformQuotaChangeIsAudited(t *testing.T) {
	rec := &quotaAuditRecorder{}
	svc := NewService(NewMemoryUsage(), clock.Fixed{T: time.Unix(1000, 0)}).WithQuotaAuditor(rec)
	plat := platformAdminCtx()
	if err := svc.PlatformSetTenantQuota(plat, "tnt_q", QuotaPolicy{IncludedHours: 7, Mode: "hard"}); err != nil {
		t.Fatal(err)
	}
	if rec.calls != 1 || rec.hours != 7 || rec.mode != "hard" || rec.actor != "platform-ops" {
		t.Fatalf("audit record: %+v", rec)
	}
	// Invalid quota changes are rejected before any audit write.
	if err := svc.PlatformSetTenantQuota(plat, "tnt_q", QuotaPolicy{IncludedHours: -1, Mode: "hard"}); err == nil {
		t.Fatal("negative quota accepted")
	}
	if rec.calls != 1 {
		t.Fatalf("invalid change was audited: calls=%d", rec.calls)
	}
}
