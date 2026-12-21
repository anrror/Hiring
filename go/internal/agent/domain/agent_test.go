package domain

import (
	"errors"
	"testing"
	"time"
)

var t0 = time.Unix(1000, 0)

func newRun(t *testing.T, needsApproval bool) *AgentRun {
	t.Helper()
	r, err := NewRun("tnt_a", AgentScreening, "application:app_1", "u1", needsApproval, t0)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRunApprovalGate(t *testing.T) {
	r := newRun(t, true)
	if err := r.Approve("u2", t0); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("approve before complete err = %v", err)
	}
	if err := r.Complete("mock", "mock", "", "{}", 10, 20, t0); err != nil {
		t.Fatal(err)
	}
	if r.Status() != RunCompleted {
		t.Fatalf("status = %s", r.Status())
	}
	if err := r.Approve("u1", t0); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("self-approval err = %v, want ErrInvalidTransition", err)
	}
	if err := r.Approve("u2", t0); err != nil {
		t.Fatal(err)
	}
	if r.Status() != RunApproved {
		t.Fatalf("status = %s", r.Status())
	}
	if err := r.Reject("u3", t0); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("reject after approve err = %v", err)
	}
}

func TestRunRejectAfterComplete(t *testing.T) {
	r := newRun(t, true)
	_ = r.Complete("mock", "mock", "", "{}", 0, 0, t0)
	if err := r.Reject("u2", t0); err != nil {
		t.Fatal(err)
	}
	if r.Status() != RunRejected {
		t.Fatalf("status = %s", r.Status())
	}
}

func TestRunNoApprovalNeeded(t *testing.T) {
	r := newRun(t, false)
	_ = r.Complete("mock", "mock", "", "{}", 0, 0, t0)
	if err := r.Approve("u2", t0); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("err = %v", err)
	}
}

func TestRunStepsAndFail(t *testing.T) {
	r := newRun(t, true)
	if err := r.AddStep(Step{Name: "load_job", Status: "done", StartedAt: t0}); err != nil {
		t.Fatal(err)
	}
	if err := r.Fail("provider timeout", t0); err != nil {
		t.Fatal(err)
	}
	if r.Status() != RunFailed {
		t.Fatalf("status = %s", r.Status())
	}
	if err := r.AddStep(Step{Name: "x", Status: "done", StartedAt: t0}); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("err = %v", err)
	}
	if err := r.Complete("mock", "mock", "", "{}", 0, 0, t0); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("complete after fail err = %v", err)
	}
}

func TestRunRejectsUnknownAgentAndMissingInput(t *testing.T) {
	if _, err := NewRun("tnt_a", AgentKind("x"), "ref", "u1", true, t0); err == nil {
		t.Fatal("unknown agent must fail")
	}
	if _, err := NewRun("tnt_a", AgentJobIntake, "", "u1", true, t0); err == nil {
		t.Fatal("missing input ref must fail")
	}
}
