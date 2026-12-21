package application

import (
	"context"
	"strings"
	"testing"
	"time"

	agentmemory "github.com/anrror/Hiring/go/internal/agent/adapters/memory"
	domain "github.com/anrror/Hiring/go/internal/agent/domain"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
)

type fakeMemory struct {
	entries []MemoryEntry
	err     error
	calls   int
	tenant  string
	limit   int
}

func (f *fakeMemory) ActiveMemory(_ context.Context, tenantID string, limit int) ([]MemoryEntry, error) {
	f.calls++
	f.tenant = tenantID
	f.limit = limit
	return f.entries, f.err
}

// TestExecuteRunIncludesTenantMemory verifies active hiring memory becomes
// prompt context and the system message still forbids decisions/fabrication.
func TestExecuteRunIncludesTenantMemory(t *testing.T) {
	repo := agentmemory.NewRunRepo()
	svc := NewService(repo, nil, clock.Fixed{T: time.Unix(1000, 0)})
	mem := &fakeMemory{entries: []MemoryEntry{
		{Kind: "evidence_rule", Title: "证据规则", Content: "没有原话证据不得给分。"},
		{Kind: "rubric_standard", Title: "技术标准", Content: "技术岗位优先验证系统设计。"},
	}}
	svc.WithMemory(mem)
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	run, err := svc.StartRun(rec, domain.AgentScreening, "application:app_1", true)
	if err != nil {
		t.Fatal(err)
	}
	model := &fakeModel{res: ModelResult{Provider: "p", Model: "m", Content: `{"summary":"draft"}`}}
	svc.WithModelInvoker(model)
	if _, err := svc.ExecuteRun(rec, run.ID); err != nil {
		t.Fatal(err)
	}
	if mem.calls != 1 || mem.tenant != "tnt_a" || mem.limit != 20 {
		t.Fatalf("memory call = %+v", mem)
	}
	if len(model.req.Messages) != 2 {
		t.Fatalf("messages = %d", len(model.req.Messages))
	}
	user := model.req.Messages[1].Content
	if !strings.Contains(user, "证据规则") || !strings.Contains(user, "没有原话证据不得给分。") || !strings.Contains(user, "系统设计") {
		t.Fatalf("memory missing from prompt: %q", user)
	}
	system := model.req.Messages[0].Content
	if !strings.Contains(system, "never make hiring decisions") || !strings.Contains(system, "do not invent") {
		t.Fatalf("system guardrail lost: %q", system)
	}
}

// TestExecuteRunWithoutMemoryHasNoMemorySection verifies the prompt is
// unchanged when no provider is configured, and that empty active memory adds no
// dangling section header.
func TestExecuteRunWithoutMemoryHasNoMemorySection(t *testing.T) {
	repo := agentmemory.NewRunRepo()
	svc := NewService(repo, nil, clock.Fixed{T: time.Unix(1000, 0)})
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	run, _ := svc.StartRun(rec, domain.AgentReview, "session:int_1", true)
	model := &fakeModel{res: ModelResult{Provider: "p", Model: "m", Content: `{}`}}
	svc.WithModelInvoker(model)
	if _, err := svc.ExecuteRun(rec, run.ID); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(model.req.Messages[1].Content, "hiring memory") {
		t.Fatalf("memory section present without provider: %q", model.req.Messages[1].Content)
	}

	svc2 := NewService(agentmemory.NewRunRepo(), nil, clock.Fixed{T: time.Unix(1000, 0)}).WithMemory(&fakeMemory{})
	run2, _ := svc2.StartRun(rec, domain.AgentReview, "session:int_2", true)
	model2 := &fakeModel{res: ModelResult{Provider: "p", Model: "m", Content: `{}`}}
	svc2.WithModelInvoker(model2)
	if _, err := svc2.ExecuteRun(rec, run2.ID); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(model2.req.Messages[1].Content), "hiring memory") {
		t.Fatalf("empty memory added a section: %q", model2.req.Messages[1].Content)
	}
}

// TestExecuteRunFailsClosedWhenMemoryUnavailable verifies a memory read failure
// aborts before the model is called (no draft without tenant guardrails).
func TestExecuteRunFailsClosedWhenMemoryUnavailable(t *testing.T) {
	repo := agentmemory.NewRunRepo()
	svc := NewService(repo, nil, clock.Fixed{T: time.Unix(1000, 0)}).WithMemory(&fakeMemory{err: context.DeadlineExceeded})
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	run, _ := svc.StartRun(rec, domain.AgentScreening, "application:app_1", true)
	model := &fakeModel{}
	svc.WithModelInvoker(model)
	if _, err := svc.ExecuteRun(rec, run.ID); err == nil {
		t.Fatal("run succeeded although memory read failed")
	}
	if model.calls != 0 {
		t.Fatalf("model called %d times", model.calls)
	}
	stored, _ := repo.FindByID(context.Background(), "tnt_a", run.ID)
	if stored == nil || stored.Status() != domain.RunRunning {
		t.Fatalf("run status after memory failure = %v", stored)
	}
}
