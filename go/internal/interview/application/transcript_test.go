package application

import (
	"context"
	"errors"
	"testing"
	"time"

	memory "github.com/anrror/Hiring/go/internal/interview/adapters/memory"
	domain "github.com/anrror/Hiring/go/internal/interview/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

func transcriptService() *Service {
	return NewService(Options{
		Repo:        memory.NewSessionRepo(),
		Transcripts: memory.NewTranscriptRepo(),
		Bus:         events.NewMemoryBus(),
		Clock:       clock.Fixed{T: time.Unix(1000, 0)},
	})
}

func consentedSession(t *testing.T, svc *Service) string {
	t.Helper()
	ctx := authedCtx("u1", "tnt_a", auth.RoleRecruiter)
	v, err := svc.CreateSession(ctx, CreateSessionRequest{CandidateID: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GrantConsent(ctx, v.ID, []string{"recording", "transcribe", "ai_evaluate"}, "v1"); err != nil {
		t.Fatal(err)
	}
	return v.ID
}

func TestAddTranscriptVersionsAndLatest(t *testing.T) {
	svc := transcriptService()
	ctx := authedCtx("u1", "tnt_a", auth.RoleRecruiter)
	sessionID := consentedSession(t, svc)
	seg := []domain.TranscriptSegment{{Speaker: "candidate", StartMs: 0, EndMs: 500, Text: "I built the platform"}}
	v1, err := svc.AddTranscript(ctx, sessionID, "mock", seg)
	if err != nil {
		t.Fatalf("add first: %v", err)
	}
	if v1.Version != 1 || v1.Status != "final" || v1.Text != "I built the platform" {
		t.Fatalf("v1 = %+v", v1)
	}
	seg2 := []domain.TranscriptSegment{{Speaker: "candidate", StartMs: 0, EndMs: 600, Text: "I built it again"}}
	v2, err := svc.AddTranscript(ctx, sessionID, "mock", seg2)
	if err != nil {
		t.Fatalf("add second: %v", err)
	}
	if v2.Version != 2 {
		t.Fatalf("v2 version = %d, want 2", v2.Version)
	}
	// The latest transcript is the newest version; the first stays immutable.
	latest, err := svc.LatestTranscript(ctx, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if latest.Version != 2 || latest.Text != "I built it again" {
		t.Fatalf("latest = %+v", latest)
	}
}

func TestTranscriptRequiresTranscribeConsent(t *testing.T) {
	svc := transcriptService()
	ctx := authedCtx("u1", "tnt_a", auth.RoleRecruiter)
	v, _ := svc.CreateSession(ctx, CreateSessionRequest{CandidateID: "c1"})
	seg := []domain.TranscriptSegment{{Text: "some speech"}}
	// No consent at all.
	var ae *apperr.Error
	if _, err := svc.AddTranscript(ctx, v.ID, "mock", seg); !errors.As(err, &ae) || ae.Code != "FORBIDDEN" {
		t.Fatalf("no consent err = %v, want FORBIDDEN", err)
	}
	// Recording granted but transcription not granted: still refused.
	if _, err := svc.GrantConsent(ctx, v.ID, []string{"recording", "ai_evaluate"}, "v1"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddTranscript(ctx, v.ID, "mock", seg); !errors.As(err, &ae) || ae.Code != "FORBIDDEN" {
		t.Fatalf("no transcribe scope err = %v, want FORBIDDEN", err)
	}
}

func TestTranscriptIsolationAndMissing(t *testing.T) {
	svc := transcriptService()
	ctxA := authedCtx("u1", "tnt_a", auth.RoleRecruiter)
	ctxB := authedCtx("u2", "tnt_b", auth.RoleRecruiter)
	sid := consentedSession(t, svc)
	if _, err := svc.LatestTranscript(ctxA, sid); err == nil {
		t.Fatal("transcript returned before any was added")
	}
	if _, err := svc.AddTranscript(ctxA, sid, "mock", []domain.TranscriptSegment{{Text: "hello"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.LatestTranscript(ctxB, sid); err == nil {
		t.Fatal("tenant B read tenant A transcript")
	}
	// Interviewer/observer cannot create transcripts (recruiter/admin only).
	iv := tenant.With(context.Background(), tenant.ID("tnt_a"))
	iv = auth.With(iv, auth.Principal{UserID: "i1", TenantID: "tnt_a", Role: auth.RoleInterviewer})
	var ae *apperr.Error
	if _, err := svc.AddTranscript(iv, sid, "mock", []domain.TranscriptSegment{{Text: "x"}}); !errors.As(err, &ae) || ae.Code != "FORBIDDEN" {
		t.Fatalf("interviewer add transcript err = %v, want FORBIDDEN", err)
	}
}

func TestTranscriptEventCarriesNoSpeech(t *testing.T) {
	bus := events.NewMemoryBus()
	seen := 0
	bus.Subscribe("interview.transcript_added", func(_ context.Context, env events.Envelope) error {
		seen++
		for _, forbidden := range []string{"I built", "quote"} {
			if _, ok := env.Payload.(map[string]any)[forbidden]; ok {
				t.Errorf("speech leaked into event payload: %v", env.Payload)
			}
		}
		if env.Name != "interview.transcript_added" {
			t.Errorf("event name = %q", env.Name)
		}
		return nil
	})
	svc := NewService(Options{Repo: memory.NewSessionRepo(), Transcripts: memory.NewTranscriptRepo(), Bus: bus, Clock: clock.Fixed{T: time.Unix(1000, 0)}})
	ctx := authedCtx("u1", "tnt_a", auth.RoleRecruiter)
	sid := consentedSession(t, svc)
	if _, err := svc.AddTranscript(ctx, sid, "mock", []domain.TranscriptSegment{{Text: "I built the payments platform"}}); err != nil {
		t.Fatal(err)
	}
	if seen != 1 {
		t.Fatalf("transcript event count = %d, want 1", seen)
	}
}
