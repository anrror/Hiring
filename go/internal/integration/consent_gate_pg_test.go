//go:build pgtest

package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	evidenceapp "github.com/anrror/Hiring/go/internal/evidence/application"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
)

// TestConsentGateAndWithdrawalPurgeOnPostgres verifies on the durable system:
// AI evaluation requires the ai_evaluate consent purpose, and withdrawal
// deletes persisted scorecards while the audit chain keeps the withdrawal.
func TestConsentGateAndWithdrawalPurgeOnPostgres(t *testing.T) {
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
	tenantID := "tnt_consent_" + idgenSuffix()
	ensureTenantForTest(t, ctx, tenantID)

	sys := NewPostgresSystemDurable(appDB, dispDB, clock.System{}, false)
	rec := ContextFor("pg-consent-rec", tenantID, string(auth.RoleRecruiter))
	adm := ContextFor("pg-consent-adm", tenantID, string(auth.RoleAdmin))
	// A scorecard may only reference a real rubric version; seed one through the
	// Interview service (the same path the API uses).
	rubric, err := sys.Interview.CreateRubric(adm, standardRubricRequest())
	if err != nil {
		t.Fatalf("seed rubric: %v", err)
	}
	rubID := rubric.ID

	sess, err := sys.Interview.CreateSession(rec, interviewReq("c1", "job_pg"))
	if err != nil {
		t.Fatal(err)
	}
	// Without consent the AI draft is forbidden (403).
	_, err = sys.Evidence.CreateDraft(rec, evidenceapp.CreateDraftRequest{
		SessionID: sess.ID, RubricID: rubID, RubricVersion: 1, CompetencyIDs: []string{"c1"},
	})
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != "FORBIDDEN" {
		t.Fatalf("draft without consent = %v, want FORBIDDEN", err)
	}
	if _, err := sys.Interview.GrantConsent(rec, sess.ID, []string{"recording", "ai_evaluate"}, "v1"); err != nil {
		t.Fatal(err)
	}
	eval, err := sys.Evidence.CreateDraft(rec, evidenceapp.CreateDraftRequest{
		SessionID: sess.ID, RubricID: rubID, RubricVersion: 1, CompetencyIDs: []string{"c1"},
	})
	if err != nil {
		t.Fatalf("draft with consent: %v", err)
	}
	// Withdrawal deletes the persisted scorecard.
	if _, err := sys.Interview.WithdrawConsent(rec, sess.ID); err != nil {
		t.Fatal(err)
	}
	// The purge reaction runs on event delivery; durable mode needs a drain.
	if err := sys.Outbox.Drain(ctx, 200); err != nil {
		t.Fatalf("drain: %v", err)
	}
	var remaining int
	if err := appDB.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		return q.QueryRow(ctx, "SELECT count(*) FROM evaluations WHERE tenant_id=$1 AND session_id=$2", tenantID, sess.ID).Scan(&remaining)
	}); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("evaluations after withdrawal = %d, want 0 (eval %s)", remaining, eval.ID)
	}
	// The withdrawal is still in the append-only audit chain.
	entries, err := sys.Audit.List(adm, 200)
	if err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, e := range entries {
		if e.Action == "interview.consent_withdrawn" {
			seen = true
		}
	}
	if !seen {
		t.Fatal("withdrawal audit entry missing")
	}
	_ = time.Second
}

func idgenSuffix() string {
	return idgen.New("c")[2:]
}
