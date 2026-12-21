package integration

import (
	"context"

	auditapp "github.com/anrror/Hiring/go/internal/audit/application"
	auditdomain "github.com/anrror/Hiring/go/internal/audit/domain"
	billingapp "github.com/anrror/Hiring/go/internal/billing/application"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	tenantapp "github.com/anrror/Hiring/go/internal/tenant/application"
)

// tenantAuditor records control-plane tenant actions (create/suspend/
// reactivate/close/cell) into the audited tenant's chain. The actor comes from
// the request context: only a platform administrator passes PlatformGuard, so
// the recorded actor is always that operator. Attribution is also kept in the
// entry metadata (actor_scope=platform) so the chain distinguishes control-plane
// actions from tenant-member actions.
type tenantAuditor struct {
	audit *auditapp.Service
}

// newTenantAuditor returns the concrete type so it can satisfy both the tenant
// and billing audit ports when wired at the composition root.
func newTenantAuditor(audit *auditapp.Service) *tenantAuditor {
	return &tenantAuditor{audit: audit}
}

func (a *tenantAuditor) RecordTenantEvent(ctx context.Context, tenantID, action, entityID string, metadata map[string]any) error {
	p, err := auth.PlatformGuard(ctx)
	if err != nil {
		// Only platform admins reach the tenant service; an unexpected caller
		// is attributed to the system rather than silently accepted.
		p = auth.Principal{}
	}
	actorID := p.UserID
	actorType := auditdomain.ActorUser
	if actorID == "" {
		actorID = "platform"
	}
	meta := map[string]any{"actor_scope": "platform"}
	for k, v := range metadata {
		meta[k] = v
	}
	return a.audit.Record(ctx, tenantID, actorType, actorID, action, "tenant", entityID, meta)
}

// RecordQuotaChange records a platform-admin quota change for a tenant.
func (a *tenantAuditor) RecordQuotaChange(ctx context.Context, tenantID, actorID string, includedHours float64, mode string) error {
	meta := map[string]any{"actor_scope": "platform", "included_hours": includedHours, "mode": mode}
	if actorID == "" {
		actorID = "platform"
	}
	return a.audit.Record(ctx, tenantID, auditdomain.ActorUser, actorID, "platform.tenant_quota_set", "tenant", tenantID, meta)
}

var (
	_ tenantapp.Auditor       = (*tenantAuditor)(nil)
	_ billingapp.QuotaAuditor = (*tenantAuditor)(nil)
)
