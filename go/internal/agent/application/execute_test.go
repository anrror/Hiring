package application

import (
	"context"
	"errors"
	"testing"
	"time"

	memory "github.com/anrror/Hiring/go/internal/agent/adapters/memory"
	domain "github.com/anrror/Hiring/go/internal/agent/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
)

type fakeModel struct {
	calls int
	req   ModelRequest
	res   ModelResult
	err   error
}

func (f *fakeModel) Invoke(_ context.Context, req ModelRequest) (ModelResult, error) {
	f.calls++
	f.req = req
	return f.res, f.err
}

type fakeQuota struct{ err error }

func (q fakeQuota) CheckAIQuota(context.Context, string) error { return q.err }

func TestExecuteRunStoresModelOutputWithoutApproving(t *testing.T) {
	repo := memory.NewRunRepo()
	svc := NewService(repo, nil, clock.Fixed{T: time.Unix(1000, 0)})
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	run, err := svc.StartRun(rec, domain.AgentScreening, "application:app_1", true)
	if err != nil {
		t.Fatal(err)
	}
	model := &fakeModel{res: ModelResult{Provider: "openai-compatible", Model: "test-model",
		Content: `{"summary":"draft"}`, PromptTokens: 12, CompletionTokens: 30}}
	svc.WithModelInvoker(model)
	out, err := svc.ExecuteRun(rec, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != string(domain.RunCompleted) {
		t.Fatalf("status = %s, want completed", out.Status)
	}
	if model.calls != 1 || model.req.Kind != domain.AgentScreening || model.req.TenantID != "tnt_a" {
		t.Fatalf("model request = %+v calls=%d", model.req, model.calls)
	}
	if !model.req.JSONMode || len(model.req.Messages) != 2 {
		t.Fatalf("prompt shape: %+v", model.req)
	}
	// The run is completed and awaiting a human; it must not be approved.
	stored, err := repo.FindByID(context.Background(), "tnt_a", run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status() != domain.RunCompleted || stored.ApprovedBy() != "" {
		t.Fatalf("stored run: status=%s approvedBy=%q", stored.Status(), stored.ApprovedBy())
	}
	if stored.Model() != "test-model" || stored.Provider() != "openai-compatible" {
		t.Fatalf("stored model=%q provider=%q", stored.Model(), stored.Provider())
	}
	if stored.PromptTokens() != 12 || stored.CompletionTokens() != 30 {
		t.Fatalf("tokens = %d/%d", stored.PromptTokens(), stored.CompletionTokens())
	}
	if stored.OutputJSON() != `{"summary":"draft"}` {
		t.Fatalf("output = %q", stored.OutputJSON())
	}
	// Executing an already completed run is a conflict, not a second model call.
	if _, err := svc.ExecuteRun(rec, run.ID); err == nil {
		t.Fatal("completed run executed again")
	}
	if model.calls != 1 {
		t.Fatalf("model called again: %d", model.calls)
	}
}

func TestExecuteRunWithoutGatewayIsUnavailable(t *testing.T) {
	svc := NewService(memory.NewRunRepo(), nil, nil)
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	run, _ := svc.StartRun(rec, domain.AgentJobIntake, "job:job_1", true)
	_, err := svc.ExecuteRun(rec, run.ID)
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != "MODEL_NOT_CONFIGURED" || ae.HTTPStatus != 503 {
		t.Fatalf("err = %v, want 503 MODEL_NOT_CONFIGURED", err)
	}
}

func TestExecuteRunMarksFailedOnProviderError(t *testing.T) {
	repo := memory.NewRunRepo()
	svc := NewService(repo, nil, clock.Fixed{T: time.Unix(1000, 0)})
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	run, _ := svc.StartRun(rec, domain.AgentReview, "session:int_1", true)
	svc.WithModelInvoker(&fakeModel{err: errors.New("upstream 500")})
	_, err := svc.ExecuteRun(rec, run.ID)
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != "MODEL_UPSTREAM_ERROR" || ae.HTTPStatus != 502 {
		t.Fatalf("err = %v, want 502 MODEL_UPSTREAM_ERROR", err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("generic upstream error must not be reported as timeout")
	}
	stored, _ := repo.FindByID(context.Background(), "tnt_a", run.ID)
	if stored == nil {
		t.Fatal("run lost")
	}
	// The run is failed, not stuck running, and not approved.
	if stored.Status() != domain.RunFailed || stored.ApprovedBy() != "" {
		t.Fatalf("status=%s approvedBy=%q", stored.Status(), stored.ApprovedBy())
	}
}

func TestExecuteRunTimeoutMapsTo504(t *testing.T) {
	svc := NewService(memory.NewRunRepo(), nil, clock.Fixed{T: time.Unix(1000, 0)})
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	run, _ := svc.StartRun(rec, domain.AgentReview, "session:int_1", true)
	svc.WithModelInvoker(&fakeModel{err: context.DeadlineExceeded})
	_, err := svc.ExecuteRun(rec, run.ID)
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != "MODEL_TIMEOUT" || ae.HTTPStatus != 504 {
		t.Fatalf("err = %v, want 504 MODEL_TIMEOUT", err)
	}
}

func TestExecuteRunChecksQuotaBeforeCallingModel(t *testing.T) {
	repo := memory.NewRunRepo()
	svc := NewService(repo, nil, clock.Fixed{T: time.Unix(1000, 0)})
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	model := &fakeModel{res: ModelResult{Content: "{}"}}
	svc.WithModelInvoker(model)
	// Create a running run while the tenant still has quota.
	run, err := svc.StartRun(rec, domain.AgentScreening, "application:app_1", true)
	if err != nil {
		t.Fatal(err)
	}
	// The quota is exhausted after the run was created; ExecuteRun must check
	// again before spending tokens.
	svc.WithQuotaGuard(fakeQuota{err: apperr.QuotaExceeded("AI quota exceeded")})
	if _, err := svc.ExecuteRun(rec, run.ID); err == nil {
		t.Fatal("execute accepted despite exhausted quota")
	}
	if model.calls != 0 {
		t.Fatalf("model called despite quota: %d", model.calls)
	}
	// The run remains running so it can be executed after the quota is raised.
	stored, _ := repo.FindByID(context.Background(), "tnt_a", run.ID)
	if stored == nil || stored.Status() != domain.RunRunning {
		t.Fatalf("run status = %v, want running", stored)
	}
}

func TestExecuteRunForbiddenForInterviewer(t *testing.T) {
	svc := NewService(memory.NewRunRepo(), nil, nil)
	svc.WithModelInvoker(&fakeModel{})
	ctx := ctxFor("i1", "tnt_a", auth.RoleInterviewer)
	if _, err := svc.ExecuteRun(ctx, "run_x"); err == nil {
		t.Fatal("interviewer executed a run")
	}
}
