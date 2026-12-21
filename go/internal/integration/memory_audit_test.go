package integration

import (
	"context"
	"strings"
	"testing"
	"time"

	agentapp "github.com/anrror/Hiring/go/internal/agent/application"
	agentdomain "github.com/anrror/Hiring/go/internal/agent/domain"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
)

// TestHiringMemoryEventsReachAuditChain verifies through the composed system that
// creating and deactivating hiring memory writes audit rows with the acting
// recruiter and memory identifiers (and no content text in the entity id).
func TestHiringMemoryEventsReachAuditChain(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	rec := ContextFor("recruiter-1", "tnt_a", string(auth.RoleRecruiter))
	created, err := sys.Memory.Create(rec, memoryCreateReq("evidence_rule", "证据规则", "没有原话证据不得给分。"))
	if err != nil {
		t.Fatalf("create memory: %v", err)
	}
	inactive := false
	if _, err := sys.Memory.Update(rec, created.ID, memoryUpdateReq(nil, nil, &inactive)); err != nil {
		t.Fatalf("update memory: %v", err)
	}
	entries, err := sys.Audit.List(ContextFor("auditor-1", "tnt_a", string(auth.RoleAuditor)), 200)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, e := range entries {
		switch e.Action {
		case "hiring_memory.created", "hiring_memory.updated":
			seen[e.Action]++
			if e.ActorType != "user" || e.ActorID != "recruiter-1" {
				t.Errorf("%s actor = %s/%s", e.Action, e.ActorType, e.ActorID)
			}
			if e.EntityType != "hiring_memory" || e.EntityID != created.ID {
				t.Errorf("%s entity = %s/%s, want hiring_memory/%s", e.Action, e.EntityType, e.EntityID, created.ID)
			}
		}
	}
	if seen["hiring_memory.created"] != 1 || seen["hiring_memory.updated"] != 1 {
		t.Fatalf("audit actions = %v", seen)
	}
	// Another tenant's chain must not see these rows.
	other, err := sys.Audit.List(ContextFor("auditor-2", "tnt_b", string(auth.RoleAuditor)), 50)
	if err != nil || len(other) != 0 {
		t.Fatalf("tenant B audit = %d, %v", len(other), err)
	}
}

// TestAgentExecuteUsesTenantMemoryThroughSystem verifies the composed wiring:
// an agent run executed in the memory system includes the tenant's active
// memory in the model request and excludes deactivated memory. The model is a
// fake invoked through the Agent service; the MemoryProvider is the real
// composition-root adapter over the real Memory service.
func TestAgentExecuteUsesTenantMemoryThroughSystem(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	rec := ContextFor("recruiter-1", "tnt_a", string(auth.RoleRecruiter))
	if _, err := sys.Memory.Create(rec, memoryCreateReq("rubric_standard", "技术标准", "技术岗位优先验证系统设计。")); err != nil {
		t.Fatal(err)
	}
	dead, err := sys.Memory.Create(rec, memoryCreateReq("note", "已废弃", "不应进入提示词。"))
	if err != nil {
		t.Fatal(err)
	}
	inactive := false
	if _, err := sys.Memory.Update(rec, dead.ID, memoryUpdateReq(nil, nil, &inactive)); err != nil {
		t.Fatal(err)
	}
	model := &captureModel{res: agentapp.ModelResult{Provider: "p", Model: "m", Content: `{"summary":"ok"}`}}
	sys.Agent.WithModelInvoker(model)
	run, err := sys.Agent.StartRun(rec, agentdomain.AgentScreening, "application:app_1", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Agent.ExecuteRun(rec, run.ID); err != nil {
		t.Fatal(err)
	}
	user := model.req.Messages[1].Content
	if !strings.Contains(user, "技术标准") {
		t.Fatalf("active memory missing from composed prompt: %q", user)
	}
	if strings.Contains(user, "已废弃") || strings.Contains(user, "不应进入提示词") {
		t.Fatalf("inactive memory leaked into prompt: %q", user)
	}
}

// captureModel records the ModelRequest for assertions.
type captureModel struct {
	req agentapp.ModelRequest
	res agentapp.ModelResult
}

func (c *captureModel) Invoke(_ context.Context, req agentapp.ModelRequest) (agentapp.ModelResult, error) {
	c.req = req
	return c.res, nil
}
