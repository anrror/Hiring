package application

import (
	"errors"
	"testing"
	"time"

	memory "github.com/anrror/Hiring/go/internal/agent/adapters/memory"
	domain "github.com/anrror/Hiring/go/internal/agent/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
)

func TestRunReadModelAndAccess(t *testing.T) {
	repo := memory.NewRunRepo()
	svc := NewService(repo, nil, clock.Fixed{T: time.Unix(1000, 0)})
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	run, err := svc.StartRun(rec, domain.AgentScreening, "application:app_1", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CompleteRun(rec, run.ID, "mock", "m1", "out_ref", `{"summary":"x"}`, 11, 22); err != nil {
		t.Fatal(err)
	}
	// The view exposes output, provider/model, usage and record fields.
	got, err := svc.GetRun(rec, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "completed" || got.OutputJSON != `{"summary":"x"}` || got.OutputRef != "out_ref" ||
		got.Provider != "mock" || got.Model != "m1" || got.PromptTokens != 11 || got.CompletionTokens != 22 ||
		got.CreatedBy != "u1" || got.CreatedAt.IsZero() || got.Steps == nil {
		t.Fatalf("run view = %+v", got)
	}
	// List returns the run for admin/recruiter/auditor.
	rows, err := svc.ListRuns(rec, 10)
	if err != nil || len(rows) != 1 || rows[0].ID != run.ID {
		t.Fatalf("list = %v, %v", rows, err)
	}
	auditor := ctxFor("aud1", "tnt_a", auth.RoleAuditor)
	if rows, err := svc.ListRuns(auditor, 10); err != nil || len(rows) != 1 {
		t.Fatalf("auditor list = %v, %v", rows, err)
	}
	// Interviewer and observer may not read runs.
	var ae *apperr.Error
	iv := ctxFor("iv1", "tnt_a", auth.RoleInterviewer)
	if _, err := svc.ListRuns(iv, 10); !errors.As(err, &ae) || ae.Code != "FORBIDDEN" {
		t.Fatalf("interviewer list err = %v", err)
	}
	if _, err := svc.GetRun(iv, run.ID); !errors.As(err, &ae) || ae.Code != "FORBIDDEN" {
		t.Fatalf("interviewer get err = %v", err)
	}
	obs := ctxFor("obs1", "tnt_a", auth.RoleObserver)
	if _, err := svc.GetRun(obs, run.ID); !errors.As(err, &ae) || ae.Code != "FORBIDDEN" {
		t.Fatalf("observer get err = %v", err)
	}
	// Cross-tenant is NOT_FOUND.
	other := ctxFor("u2", "tnt_b", auth.RoleRecruiter)
	if _, err := svc.GetRun(other, run.ID); !errors.As(err, &ae) || ae.Code != "NOT_FOUND" {
		t.Fatalf("cross-tenant get err = %v", err)
	}
	// Approval record is exposed after a different human decides.
	rec2 := ctxFor("u2", "tnt_a", auth.RoleRecruiter)
	approved, err := svc.Decide(rec2, run.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if approved.Status != "approved" || approved.ApprovedBy != "u2" || approved.DecisionAt == nil {
		t.Fatalf("approved view = %+v", approved)
	}
}
