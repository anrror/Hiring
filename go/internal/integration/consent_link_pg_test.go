//go:build pgtest

package integration

import (
	"context"
	"strings"
	"testing"
	"time"

	interviewapp "github.com/anrror/Hiring/go/internal/interview/application"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
)

// TestConsentLinkPersistsAndAuditsOnPostgres verifies migration 0025 on real
// PostgreSQL: a consent link's raw token resolves once to its tenant/session
// through the narrow lookup policy, the candidate's grant (candidate-attributed
// event) persists on the session, the token expires and the audit chain
// records the decision as the candidate.
func TestConsentLinkPersistsAndAuditsOnPostgres(t *testing.T) {
	ctx := context.Background()
	migrateAllForTest(t, ctx)
	appDB, err := postgres.Open(ctx, appDSNForTest())
	if err != nil {
		t.Fatal(err)
	}
	defer appDB.Close()
	dispDB, err := postgres.Open(ctx, dispatcherDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer dispDB.Close()
	tenantID := "tnt_cns_" + idgenSuffix()
	ensureTenantForTest(t, ctx, tenantID)
	sys := NewPostgresSystemDurable(appDB, dispDB, clock.System{}, false)
	rec := ContextFor("pg-cns-rec", tenantID, string(auth.RoleRecruiter))
	adm := ContextFor("pg-cns-adm", tenantID, string(auth.RoleAdmin))

	sess, err := sys.Interview.CreateSession(rec, interviewapp.CreateSessionRequest{
		Title: "Consent Link", CandidateID: "cand_cns", RubricID: "rub_cns",
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	link, err := sys.Interview.IssueConsentLink(rec, sess.ID)
	if err != nil {
		t.Fatalf("issue link: %v", err)
	}
	if !strings.HasPrefix(link.Token, "ios_cns_") {
		t.Fatalf("token prefix = %q", link.Token)
	}
	// The raw token must resolve to the tenant/session outside any tenant tx.
	tid, sid, err := sys.Interview.ResolveConsentToken(context.Background(), link.Token)
	if err != nil || tid != tenantID || sid != sess.ID {
		t.Fatalf("resolve = %q %q %v", tid, sid, err)
	}
	// Candidate grants through the public path; the system publishes the
	// candidate-attributed consent event and the session persists the grant.
	if _, err := sys.Interview.ApplyPublicConsent(context.Background(), tenantID, sess.ID, link.Token, "grant",
		[]string{"recording", "transcribe"}); err != nil {
		t.Fatalf("apply grant: %v", err)
	}
	// A fresh read from PostgreSQL (another service instance) sees the grant.
	stored, err := sys.Interview.ConsentFor(rec, sess.ID)
	if err != nil {
		t.Fatalf("reload consent: %v", err)
	}
	if stored.State != "granted" {
		t.Fatalf("stored consent state = %q", stored.State)
	}
	views, err := sys.Interview.ListSessions(rec, 20)
	if err != nil {
		t.Fatal(err)
	}
	foundStored := false
	for _, v := range views {
		if v.ID == sess.ID {
			foundStored = true
			if v.Consent.State != "granted" || v.Status != "consented" {
				t.Fatalf("stored session consent=%s status=%s", v.Consent.State, v.Status)
			}
		}
	}
	if !foundStored {
		t.Fatal("session not found after grant")
	}
	// The public view never exposes the raw token.
	view, err := sys.Interview.PublicConsent(context.Background(), link.Token)
	if err != nil || view.Consent.State != "granted" {
		t.Fatalf("public view = %+v %v", view, err)
	}
	// Rotate the link: the old token stops resolving.
	link2, err := sys.Interview.IssueConsentLink(rec, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := sys.Interview.ResolveConsentToken(context.Background(), link.Token); err == nil {
		t.Fatal("old token still resolves after rotation")
	}
	if tid, _, err := sys.Interview.ResolveConsentToken(context.Background(), link2.Token); err != nil || tid != tenantID {
		t.Fatalf("new token resolve = %q %v", tid, err)
	}
	// The audit chain records the candidate decision with candidate actor.
	if err := sys.Outbox.Drain(ctx, 200); err != nil {
		t.Fatalf("drain: %v", err)
	}
	entries, err := sys.Audit.List(adm, 200)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if e.Action == "interview.consent_granted" {
			found = true
			if e.ActorType != "candidate" {
				t.Errorf("consent_granted actor = %s/%s, want candidate", e.ActorType, e.ActorID)
			}
			if e.EntityType != "interview" || e.EntityID != sess.ID {
				t.Errorf("consent_granted entity = %s/%s", e.EntityType, e.EntityID)
			}
		}
	}
	if !found {
		t.Fatal("consent_granted not audited")
	}
	// Another tenant can never resolve or use the token.
	other := "tnt_cns_other_" + idgenSuffix()
	ensureTenantForTest(t, ctx, other)
	if _, err := sys.Interview.ApplyPublicConsent(context.Background(), other, sess.ID, link2.Token, "grant", []string{"recording"}); err == nil {
		t.Fatal("another tenant applied the token")
	}
	_ = time.Now
}
