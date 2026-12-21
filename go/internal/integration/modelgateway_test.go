package integration

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	agentdomain "github.com/anrror/Hiring/go/internal/agent/domain"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/modelgateway/openaicompat"
)

// TestAgentExecuteThroughOpenAICompatibleGateway verifies the full path from a
// composed system through the model gateway adapter to a fake provider, and
// that JSON content is extracted, usage metered and the run left unapproved.
func TestAgentExecuteThroughOpenAICompatibleGateway(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("auth header missing")
		}
		_, _ = w.Write([]byte("{\"choices\":[{\"message\":{\"content\":\"```json\\n{\\\"summary\\\":\\\"draft\\\",\\\"items\\\":[]}\\n```\"}}],\"usage\":{\"prompt_tokens\":20,\"completion_tokens\":30}}"))
	}))
	defer srv.Close()
	gw, err := openaicompat.New(openaicompat.Config{BaseURL: srv.URL + "/v1", APIKey: "test-key", Model: "fake-model", RoleModels: map[string]string{"screening_agent": "screening-model"}})
	if err != nil {
		t.Fatal(err)
	}
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)}).WithModelGateway(gw)
	tenantID := "tnt_gateway"
	rec := ContextFor("rec-1", tenantID, string(auth.RoleRecruiter))
	run, err := sys.Agent.StartRun(rec, agentdomain.AgentScreening, "application:app_1", true)
	if err != nil {
		t.Fatal(err)
	}
	out, err := sys.Agent.ExecuteRun(rec, run.ID)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if out.Status != string(agentdomain.RunCompleted) {
		t.Fatalf("status = %s", out.Status)
	}
	if calls != 1 {
		t.Fatalf("provider calls = %d", calls)
	}
	// Token usage metered via the agent usage port.
	view, err := sys.Billing.PlatformTenantUsage(platformCtxIntegration(), tenantID, time.Time{}, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if view.Tokens != 50 {
		t.Fatalf("tokens = %v, want 50", view.Tokens)
	}
	// Approval still requires a different human and cannot happen automatically.
	if _, err := sys.Agent.Decide(rec, run.ID, true); err == nil {
		t.Fatal("creator approved own run")
	}
}

// TestAgentExecuteWithoutGatewayReturnsExplicitError verifies no fabricated
// output when no provider is configured.
func TestAgentExecuteWithoutGatewayReturnsExplicitError(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	rec := ContextFor("rec-1", "tnt_nogw", string(auth.RoleRecruiter))
	run, err := sys.Agent.StartRun(rec, agentdomain.AgentJobIntake, "job:job_1", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Agent.ExecuteRun(rec, run.ID); err == nil {
		t.Fatal("execute without gateway succeeded")
	}
}
