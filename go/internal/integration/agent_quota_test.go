package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	agentdomain "github.com/anrror/Hiring/go/internal/agent/domain"
	billingapp "github.com/anrror/Hiring/go/internal/billing/application"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
)

// TestAgentRunHonoursHardQuota verifies the Agent context checks the tenant's AI
// quota through the Billing adapter before starting a run and refuses when the
// hard quota is exhausted.
func TestAgentRunHonoursHardQuota(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	tenantID := "tnt_quota_agent"
	ctx := ContextFor("rec-1", tenantID, string(auth.RoleRecruiter))
	adm := ContextFor("adm-1", tenantID, string(auth.RoleAdmin))

	// Exhaust a one-hour hard quota.
	if _, err := sys.Billing.AddUsageFromMinutes(ctx, tenantID, "int_q", 90, "quota-idem-1"); err != nil {
		t.Fatal(err)
	}
	if err := sys.Billing.SetQuota(adm, billingapp.QuotaPolicy{IncludedHours: 1, Mode: "hard"}); err != nil {
		t.Fatal(err)
	}
	_, err := sys.Agent.StartRun(ctx, agentdomain.AgentScreening, "application:app_1", true)
	if err == nil {
		t.Fatal("agent run started despite exhausted hard quota")
	}
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != "AI_QUOTA_EXCEEDED" || ae.HTTPStatus != 402 {
		t.Fatalf("quota error = %v", err)
	}
	if ae.Detail["used_hours"] == nil || ae.Detail["included_hours"] == nil {
		t.Fatalf("quota detail missing: %+v", ae.Detail)
	}
	// Soft mode and a raised quota allow the run.
	if err := sys.Billing.SetQuota(adm, billingapp.QuotaPolicy{IncludedHours: 1, Mode: "soft"}); err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Agent.StartRun(ctx, agentdomain.AgentScreening, "application:app_1", true); err != nil {
		t.Fatalf("soft quota blocked run: %v", err)
	}
}

// TestAgentCompletionMetersTokens verifies model token usage is recorded once
// per completion through the billing metering port.
func TestAgentCompletionMetersTokens(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	tenantID := "tnt_agent_meter"
	ctx := ContextFor("rec-1", tenantID, string(auth.RoleRecruiter))
	run, err := sys.Agent.StartRun(ctx, agentdomain.AgentJobIntake, "job:job_1", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Agent.CompleteRun(ctx, run.ID, "openai", "gpt-test", "", "{}", 100, 250); err != nil {
		t.Fatal(err)
	}
	view, err := sys.Billing.PlatformTenantUsage(platformCtxIntegration(), tenantID, time.Time{}, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if view.Tokens != 350 {
		t.Fatalf("recorded tokens = %v, want 350", view.Tokens)
	}
}

func platformCtxIntegration() context.Context {
	return auth.With(context.Background(), auth.Principal{UserID: "platform-ops", PlatformAdmin: true})
}
