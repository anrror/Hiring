package integration

import (
	"context"
	"errors"

	agentapp "github.com/anrror/Hiring/go/internal/agent/application"
	billingapp "github.com/anrror/Hiring/go/internal/billing/application"
	billingdomain "github.com/anrror/Hiring/go/internal/billing/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
)

// agentQuota adapts the Billing context to the Agent context's quota port. It
// is the only place that knows both contexts, which keeps Agent free of a
// Billing import.
type agentQuota struct {
	billing *billingapp.Service
}

func newAgentQuota(billing *billingapp.Service) agentapp.QuotaGuard {
	return &agentQuota{billing: billing}
}

func (q *agentQuota) CheckAIQuota(ctx context.Context, tenantID string) error {
	err := q.billing.CheckQuota(ctx, tenantID)
	if err == nil {
		return nil
	}
	var exceeded *billingapp.QuotaExceededError
	if errors.As(err, &exceeded) {
		return apperr.QuotaExceeded("AI quota exceeded").WithDetail(map[string]any{
			"used_hours":     exceeded.Used,
			"included_hours": exceeded.Included,
		})
	}
	return apperr.Internal(err)
}

// agentUsage adapts Billing's metering store to the Agent context's usage port.
// Token counts are recorded with an idempotency key derived from the run, so a
// retried completion is not double-billed.
type agentUsage struct {
	billing *billingapp.Service
}

func newAgentUsage(billing *billingapp.Service) agentapp.UsageRecorder {
	return &agentUsage{billing: billing}
}

func (u *agentUsage) RecordLLMTokens(ctx context.Context, tenantID, refID, idemKey string, tokens int) error {
	if tokens <= 0 {
		return nil
	}
	_, err := u.billing.RecordUsage(ctx, tenantID, billingdomain.UsageEvent{
		Metric:         billingdomain.MetricLLMTokens,
		Quantity:       float64(tokens),
		Unit:           "token",
		Source:         "agent",
		RefType:        "agent_run",
		RefID:          refID,
		IdempotencyKey: idemKey,
	})
	return err
}
