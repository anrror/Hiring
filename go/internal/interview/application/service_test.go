package application

import (
	"context"
	"errors"
	"testing"
	"time"

	memory "github.com/anrror/Hiring/go/internal/interview/adapters/memory"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

func authedCtx(user, tenantID string, role auth.Role) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID(tenantID))
	ctx = auth.With(ctx, auth.Principal{UserID: user, TenantID: tenant.ID(tenantID), Role: role})
	return ctx
}

func newTestService() *Service {
	return NewService(Options{
		Repo:  memory.NewSessionRepo(),
		Bus:   events.NewMemoryBus(),
		Clock: clock.Fixed{T: time.Unix(1000, 0)},
	})
}

func TestCreateSessionRecruiter(t *testing.T) {
	svc := newTestService()
	view, err := svc.CreateSession(authedCtx("u1", "tnt_a", auth.RoleRecruiter), CreateSessionRequest{
		Title: "Backend", CandidateID: "cand_1", RubricID: "rub_1",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if view.ID == "" || view.Status != "created" {
		t.Fatalf("unexpected view: %+v", view)
	}
	if view.Interviewer != "u1" {
		t.Fatalf("interviewer = %q, want u1", view.Interviewer)
	}
}

func TestCreateSessionInterviewerForbidden(t *testing.T) {
	svc := newTestService()
	_, err := svc.CreateSession(authedCtx("u2", "tnt_a", auth.RoleInterviewer), CreateSessionRequest{
		CandidateID: "cand_1",
	})
	assertAppErr(t, err, "FORBIDDEN")
}

func TestCreateSessionTenantMismatchForbidden(t *testing.T) {
	svc := newTestService()
	ctx := tenant.With(context.Background(), tenant.ID("tnt_b"))
	ctx = auth.With(ctx, auth.Principal{UserID: "u1", TenantID: "tnt_a", Role: auth.RoleAdmin})
	_, err := svc.CreateSession(ctx, CreateSessionRequest{CandidateID: "cand_1"})
	assertAppErr(t, err, "FORBIDDEN")
}

func TestCreateSessionMissingTenantContextFailsClosed(t *testing.T) {
	svc := newTestService()
	ctx := auth.With(context.Background(), auth.Principal{UserID: "u1", TenantID: "tnt_a", Role: auth.RoleAdmin})
	_, err := svc.CreateSession(ctx, CreateSessionRequest{CandidateID: "cand_1"})
	assertAppErr(t, err, "INTERNAL")
}

func TestCreateSessionMissingAuthFailsClosed(t *testing.T) {
	svc := newTestService()
	ctx := tenant.With(context.Background(), tenant.ID("tnt_a"))
	_, err := svc.CreateSession(ctx, CreateSessionRequest{CandidateID: "cand_1"})
	assertAppErr(t, err, "UNAUTHENTICATED")
}

func TestCreateSessionPlatformAdminDeniedTenantUseCase(t *testing.T) {
	svc := newTestService()
	ctx := tenant.With(context.Background(), tenant.ID("tnt_a"))
	ctx = auth.With(ctx, auth.Principal{UserID: "p1", TenantID: "tnt_a", Role: auth.RoleAdmin, PlatformAdmin: true})
	_, err := svc.CreateSession(ctx, CreateSessionRequest{CandidateID: "cand_1"})
	if err == nil {
		t.Fatal("platform admin must not use tenant interview use cases")
	}
}

func TestListSessionsTenantScoped(t *testing.T) {
	svc := newTestService()
	ctxA := authedCtx("u1", "tnt_a", auth.RoleAdmin)
	ctxB := authedCtx("u9", "tnt_b", auth.RoleAdmin)
	if _, err := svc.CreateSession(ctxA, CreateSessionRequest{CandidateID: "c1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateSession(ctxB, CreateSessionRequest{CandidateID: "c2"}); err != nil {
		t.Fatal(err)
	}
	rows, err := svc.ListSessions(ctxA, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("tenant A sees %d sessions, want 1", len(rows))
	}
	if rows[0].CandidateID != "c1" {
		t.Fatalf("tenant A saw candidate %q, want c1", rows[0].CandidateID)
	}
}

func TestGrantAndWithdrawConsent(t *testing.T) {
	svc := newTestService()
	ctx := authedCtx("u1", "tnt_a", auth.RoleRecruiter)
	view, err := svc.CreateSession(ctx, CreateSessionRequest{CandidateID: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	view, err = svc.GrantConsent(ctx, view.ID, []string{"recording", "transcribe", "ai_evaluate"}, "v1")
	if err != nil {
		t.Fatalf("grant: %v", err)
	}
	if view.Status != "consented" || view.Consent.State != "granted" {
		t.Fatalf("unexpected consent view: %+v", view)
	}
	view, err = svc.WithdrawConsent(ctx, view.ID)
	if err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if view.Consent.State != "withdrawn" || !view.ManualMode {
		t.Fatalf("withdraw result: %+v", view)
	}
}

func TestGrantConsentWithoutRecordingRejected(t *testing.T) {
	svc := newTestService()
	ctx := authedCtx("u1", "tnt_a", auth.RoleRecruiter)
	view, _ := svc.CreateSession(ctx, CreateSessionRequest{CandidateID: "c1"})
	_, err := svc.GrantConsent(ctx, view.ID, []string{"ai_evaluate"}, "v1")
	assertAppErr(t, err, "VALIDATION")
}

func TestGrantConsentCrossTenantNotFound(t *testing.T) {
	svc := newTestService()
	ctxA := authedCtx("u1", "tnt_a", auth.RoleRecruiter)
	ctxB := authedCtx("u9", "tnt_b", auth.RoleRecruiter)
	view, _ := svc.CreateSession(ctxA, CreateSessionRequest{CandidateID: "c1"})
	_, err := svc.GrantConsent(ctxB, view.ID, []string{"recording"}, "v1")
	assertAppErr(t, err, "NOT_FOUND")
}

func TestObserverAddScopedSession(t *testing.T) {
	svc := newTestService()
	ctx := authedCtx("u1", "tnt_a", auth.RoleRecruiter)
	view, _ := svc.CreateSession(ctx, CreateSessionRequest{CandidateID: "c1"})
	view, err := svc.AddObserver(ctx, view.ID, "u_obs")
	if err != nil {
		t.Fatalf("add observer: %v", err)
	}
	if len(view.Observers) != 1 || view.Observers[0] != "u_obs" {
		t.Fatalf("observers = %v", view.Observers)
	}
}

func TestEventPublishedOnSessionCreated(t *testing.T) {
	bus := events.NewMemoryBus()
	seen := 0
	bus.Subscribe("interview.session_created", func(_ context.Context, env events.Envelope) error {
		seen++
		if env.TenantID != "tnt_a" {
			t.Errorf("event tenant = %q, want tnt_a", env.TenantID)
		}
		return nil
	})
	svc := NewService(Options{Repo: memory.NewSessionRepo(), Bus: bus, Clock: clock.System{}})
	if _, err := svc.CreateSession(authedCtx("u1", "tnt_a", auth.RoleRecruiter), CreateSessionRequest{CandidateID: "c1"}); err != nil {
		t.Fatal(err)
	}
	if seen != 1 {
		t.Fatalf("events seen = %d, want 1", seen)
	}
}

func assertAppErr(t *testing.T, err error, code string) {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v, want apperr %s", err, code)
	}
	if ae.Code != code {
		t.Fatalf("code = %s, want %s", ae.Code, code)
	}
}
