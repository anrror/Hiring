package httpapi

import (
	"context"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

// tenantAdminCtxForTest builds a tenant-admin context for provisioning calls
// the test makes directly against the application services.
func tenantAdminCtxForTest(tenantID string) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID(tenantID))
	return auth.With(ctx, auth.Principal{UserID: "boot-admin", TenantID: tenant.ID(tenantID), Role: auth.RoleAdmin})
}

// startOfTestCycle and endOfTestCycle return the current UTC month window the
// billing service uses for its summary.
func startOfTestCycle() time.Time {
	now := time.Now().UTC()
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func endOfTestCycle() time.Time {
	return startOfTestCycle().AddDate(0, 1, 0)
}
