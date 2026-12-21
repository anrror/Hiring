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
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

func ctxFor(user, tenantID string, role auth.Role) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID(tenantID))
	return auth.With(ctx, auth.Principal{UserID: user, TenantID: tenant.ID(tenantID), Role: role})
}

func TestRunApprovalRequiresDifferentHuman(t *testing.T) {
	svc := NewService(memory.NewRunRepo(), nil, clock.Fixed{T: time.Unix(1000, 0)})
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	adm := ctxFor("a1", "tnt_a", auth.RoleAdmin)
	v, err := svc.StartRun(rec, domain.AgentScreening, "application:app_1", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CompleteRun(rec, v.ID, "mock", "mock", "", "{}", 10, 20); err != nil {
		t.Fatal(err)
	}
	var ae *apperr.Error
	if _, err := svc.Decide(rec, v.ID, true); !errors.As(err, &ae) || ae.Code != "CONFLICT" {
		t.Fatalf("self approval err = %v", err)
	}
	out, err := svc.Decide(adm, v.ID, true)
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if out.Status != "approved" {
		t.Fatalf("status = %s", out.Status)
	}
}

func TestRunTenantIsolation(t *testing.T) {
	svc := NewService(memory.NewRunRepo(), nil, nil)
	recA := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	recB := ctxFor("u2", "tnt_b", auth.RoleRecruiter)
	v, _ := svc.StartRun(recA, domain.AgentReview, "session:int_1", true)
	if _, err := svc.CompleteRun(recB, v.ID, "mock", "mock", "", "{}", 0, 0); err == nil {
		t.Fatal("tenant B must not complete tenant A run")
	}
}

func TestRunStartForbiddenForInterviewer(t *testing.T) {
	svc := NewService(memory.NewRunRepo(), nil, nil)
	ctx := ctxFor("u1", "tnt_a", auth.RoleInterviewer)
	if _, err := svc.StartRun(ctx, domain.AgentScreening, "x", true); err == nil {
		t.Fatal("interviewer must not start agent run")
	}
}
