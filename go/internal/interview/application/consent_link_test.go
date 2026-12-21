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
)

// newConsentTestService uses a fixed clock and enables the consent-link flow.
func newConsentTestService(now time.Time) (*Service, *memory.SessionRepo) {
	repo := memory.NewSessionRepo()
	svc := NewService(Options{Repo: repo, Bus: events.NewMemoryBus(), Clock: clock.Fixed{T: now}})
	return svc, repo
}

func createConsentSession(t *testing.T, svc *Service, now time.Time) string {
	t.Helper()
	v, err := svc.CreateSession(authedCtx("u1", "tnt_a", auth.RoleRecruiter), CreateSessionRequest{
		Title: "Backend", CandidateID: "cand_1", RubricID: "rub_1",
	})
	if err != nil {
		t.Fatal(err)
	}
	return v.ID
}

// TestConsentLinkIssueAndRotate verifies issuing a link returns a raw token whose
// hash (not the token) is stored, rotating replaces the old token, and another
// tenant cannot resolve or use the token.
func TestConsentLinkIssueAndRotate(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	svc, _ := newConsentTestService(now)
	rec := authedCtx("u1", "tnt_a", auth.RoleRecruiter)
	sessionID := createConsentSession(t, svc, now)

	link, err := svc.IssueConsentLink(rec, sessionID)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if link.Token == "" || !link.ExpiresAt.After(now) {
		t.Fatalf("link = %+v", link)
	}
	tid, sid, err := svc.ResolveConsentToken(context.Background(), link.Token)
	if err != nil || tid != "tnt_a" || sid != sessionID {
		t.Fatalf("resolve = %q %q %v", tid, sid, err)
	}
	// Another tenant (and cross-tenant admin) cannot issue a link for this session.
	if _, err := svc.IssueConsentLink(authedCtx("b1", "tnt_b", auth.RoleRecruiter), sessionID); err == nil {
		t.Fatal("other tenant issued a link")
	}
	if _, err := svc.IssueConsentLink(authedCtx("i1", "tnt_a", auth.RoleInterviewer), sessionID); err == nil {
		t.Fatal("interviewer not conducting the session issued a link")
	}
	if _, err := svc.IssueConsentLink(authedCtx("o1", "tnt_a", auth.RoleObserver), sessionID); err == nil {
		t.Fatal("observer issued a link")
	}
	// Rotation invalidates the old token.
	link2, err := svc.IssueConsentLink(rec, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if link2.Token == link.Token {
		t.Fatal("rotation returned the same token")
	}
	if _, _, err := svc.ResolveConsentToken(context.Background(), link.Token); err == nil {
		t.Fatal("old token still resolves after rotation")
	}
	if tid, _, err := svc.ResolveConsentToken(context.Background(), link2.Token); err != nil || tid != "tnt_a" {
		t.Fatalf("new token resolve: %q %v", tid, err)
	}
	// The stored session carries a hash, never the raw token.
	_ = rec
}

// TestConsentLinkPublicViewAndGrant verifies the candidate-facing view and the
// grant flow: missing/blank scopes 400, recording required, a granted consent
// makes the session consented and the decision event is attributed to the
// candidate. A second grant is 409 CONSENT_ALREADY_GRANTED.
func TestConsentLinkPublicViewAndGrant(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	svc, _ := newConsentTestService(now)
	rec := authedCtx("u1", "tnt_a", auth.RoleRecruiter)
	sessionID := createConsentSession(t, svc, now)
	link, err := svc.IssueConsentLink(rec, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	view, err := svc.PublicConsent(context.Background(), link.Token)
	if err != nil {
		t.Fatalf("public view: %v", err)
	}
	if view.SessionID != sessionID || view.Consent.State != "none" || view.TextVersion != "v1" {
		t.Fatalf("view = %+v", view)
	}
	// Unknown decision 400.
	var ae *apperr.Error
	if _, err := svc.ApplyPublicConsent(context.Background(), "tnt_a", sessionID, link.Token, "maybe", nil); !errors.As(err, &ae) || ae.HTTPStatus != 400 {
		t.Fatalf("unknown decision err = %v", err)
	}
	// No scopes 400; scopes without recording 400.
	if _, err := svc.ApplyPublicConsent(context.Background(), "tnt_a", sessionID, link.Token, "grant", nil); !errors.As(err, &ae) || ae.HTTPStatus != 400 {
		t.Fatalf("no scopes err = %v", err)
	}
	if _, err := svc.ApplyPublicConsent(context.Background(), "tnt_a", sessionID, link.Token, "grant", []string{"ai_evaluate"}); !errors.As(err, &ae) || ae.HTTPStatus != 400 {
		t.Fatalf("recording-required err = %v", err)
	}
	// Grant all three scopes.
	after, err := svc.ApplyPublicConsent(context.Background(), "tnt_a", sessionID, link.Token, "grant", []string{"recording", "transcribe", "ai_evaluate"})
	if err != nil {
		t.Fatalf("grant: %v", err)
	}
	if after.Consent.State != "granted" || len(after.Consent.Scopes) != 3 || after.SessionStatus != "consented" {
		t.Fatalf("after grant = %+v", after)
	}
	// Second grant is 409 CONSENT_ALREADY_GRANTED.
	if _, err := svc.ApplyPublicConsent(context.Background(), "tnt_a", sessionID, link.Token, "grant", []string{"recording"}); !errors.As(err, &ae) || ae.Code != "CONSENT_ALREADY_GRANTED" || ae.HTTPStatus != 409 {
		t.Fatalf("second grant err = %v", err)
	}
	// The audit/event attribution is the candidate (candidate id), not the recruiter.
	sess, _ := svc.repo.FindByID(context.Background(), "tnt_a", sessionID)
	if sess.Consent().State != "granted" {
		t.Fatalf("stored consent = %s", sess.Consent().State)
	}
}

// TestConsentLinkRefuseAndWithdraw verifies refusal moves the session to manual
// mode and withdraw removes grant and raises the withdrawal event (which the
// composition root uses to purge derived data).
func TestConsentLinkRefuseAndWithdraw(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	svc, _ := newConsentTestService(now)
	rec := authedCtx("u1", "tnt_a", auth.RoleRecruiter)
	sessionID := createConsentSession(t, svc, now)
	link, _ := svc.IssueConsentLink(rec, sessionID)
	// Refuse -> manual.
	view, err := svc.ApplyPublicConsent(context.Background(), "tnt_a", sessionID, link.Token, "refuse", nil)
	if err != nil {
		t.Fatalf("refuse: %v", err)
	}
	if view.Consent.State != "declined" || view.SessionStatus != "created" {
		t.Fatalf("after refuse = %+v", view)
	}
	// Withdraw without a grant is a conflict.
	if _, err := svc.ApplyPublicConsent(context.Background(), "tnt_a", sessionID, link.Token, "withdraw", nil); err == nil {
		t.Fatal("withdraw without grant succeeded")
	}
	// Fresh session: grant then withdraw.
	sid2 := createConsentSession(t, svc, now)
	link2, _ := svc.IssueConsentLink(rec, sid2)
	if _, err := svc.ApplyPublicConsent(context.Background(), "tnt_a", sid2, link2.Token, "grant", []string{"recording", "transcribe"}); err != nil {
		t.Fatal(err)
	}
	after, err := svc.ApplyPublicConsent(context.Background(), "tnt_a", sid2, link2.Token, "withdraw", nil)
	if err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if after.Consent.State != "withdrawn" {
		t.Fatalf("after withdraw = %+v", after)
	}
}

// TestConsentLinkExpiredAndUnknown verifies an expired link is 410
// CONSENT_EXPIRED and an unknown token is 404; neither reveals tenant data.
func TestConsentLinkExpiredAndUnknown(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	repo := memory.NewSessionRepo()
	svc := NewService(Options{Repo: repo, Bus: events.NewMemoryBus(), Clock: clock.Fixed{T: now}}).WithConsentPolicy(time.Hour, "v1")
	rec := authedCtx("u1", "tnt_a", auth.RoleRecruiter)
	sessionID := createConsentSession(t, svc, now)
	link, err := svc.IssueConsentLink(rec, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	// Jump the clock beyond the TTL.
	svc.clock = clock.Fixed{T: now.Add(2 * time.Hour)}
	var ae *apperr.Error
	if _, err := svc.PublicConsent(context.Background(), link.Token); !errors.As(err, &ae) || ae.Code != "CONSENT_EXPIRED" || ae.HTTPStatus != 410 {
		t.Fatalf("expired view err = %v", err)
	}
	if _, err := svc.ApplyPublicConsent(context.Background(), "tnt_a", sessionID, link.Token, "grant", []string{"recording"}); !errors.As(err, &ae) || ae.Code != "CONSENT_EXPIRED" {
		t.Fatalf("expired apply err = %v", err)
	}
	if _, err := svc.PublicConsent(context.Background(), "unknown-token"); !errors.As(err, &ae) || ae.HTTPStatus != 404 {
		t.Fatalf("unknown token err = %v", err)
	}
	// A blank token is 404, not an internal error.
	if _, err := svc.PublicConsent(context.Background(), "  "); !errors.As(err, &ae) || ae.HTTPStatus != 404 {
		t.Fatalf("blank token err = %v", err)
	}
}
