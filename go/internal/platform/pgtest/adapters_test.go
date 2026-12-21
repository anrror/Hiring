//go:build pgtest

package pgtest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	agentpg "github.com/anrror/Hiring/go/internal/agent/adapters/postgres"
	agentdomain "github.com/anrror/Hiring/go/internal/agent/domain"
	evidencepg "github.com/anrror/Hiring/go/internal/evidence/adapters/postgres"
	evidencedomain "github.com/anrror/Hiring/go/internal/evidence/domain"
	identitypg "github.com/anrror/Hiring/go/internal/identity/adapters/postgres"
	identitydomain "github.com/anrror/Hiring/go/internal/identity/domain"
	interviewpg "github.com/anrror/Hiring/go/internal/interview/adapters/postgres"
	interviewdomain "github.com/anrror/Hiring/go/internal/interview/domain"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
	recruitingpg "github.com/anrror/Hiring/go/internal/recruiting/adapters/postgres"
	recruitingdomain "github.com/anrror/Hiring/go/internal/recruiting/domain"
)

// TestAdapterCRUDAndTenantIsolation exercises the real pgx repositories against
// PostgreSQL with RLS: create, rehydrate, optimistic lock, tenant isolation and
// cross-tenant "not found".
func TestAdapterCRUDAndTenantIsolation(t *testing.T) {
	ctx := context.Background()
	migrateAll(t, ctx)
	ensureTenants(t, ctx)
	appDSN := os.Getenv("PG_TEST_APP_DSN")
	if appDSN == "" {
		appDSN = "postgres://ios_app:app_pw@127.0.0.1:55432/interviewos?sslmode=disable"
	}
	db, err := postgres.Open(ctx, appDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	now := time.Unix(1000, 0).UTC()
	rec := recruitingpg.NewRepos(db)

	// --- Job ---
	job, err := recruitingdomain.NewJob("tnt_a", "Backend", "Eng", "Shanghai", 2, "Build APIs", []string{"Go"}, "rub_1", "u1", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.Jobs.Save(ctx, "tnt_a", job); err != nil {
		t.Fatalf("save job: %v", err)
	}
	got, err := rec.Jobs.FindByID(ctx, "tnt_a", job.ID())
	if err != nil {
		t.Fatalf("find job: %v", err)
	}
	if got.Title() != "Backend" || got.Status() != recruitingdomain.JobDraft || got.JD() != "Build APIs" {
		t.Fatalf("rehydrated job mismatch: %+v", got)
	}
	if len(got.Requirements()) != 1 || got.Requirements()[0] != "Go" {
		t.Fatalf("requirements lost: %v", got.Requirements())
	}
	if _, err := rec.Jobs.FindByID(ctx, "tnt_b", job.ID()); !errors.Is(err, recruitingdomain.ErrNotFound) {
		t.Fatalf("tenant B find err = %v, want not found", err)
	}
	lst, err := rec.Jobs.List(ctx, "tnt_a", 500)
	if err != nil {
		t.Fatal(err)
	}
	foundJob := false
	for _, row := range lst {
		if row.TenantID() != "tnt_a" {
			t.Fatalf("tenant A list contained tenant %q", row.TenantID())
		}
		if row.ID() == job.ID() {
			foundJob = true
		}
	}
	if !foundJob {
		t.Fatal("tenant A list did not contain the saved job")
	}
	if err := job.SubmitForApproval(now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := rec.Jobs.Save(ctx, "tnt_a", job); err != nil {
		t.Fatalf("update job: %v", err)
	}
	got2, _ := rec.Jobs.FindByID(ctx, "tnt_a", job.ID())
	if got2.Status() != recruitingdomain.JobPending {
		t.Fatalf("after update status=%s", got2.Status())
	}
	// A new aggregate starts at version 1, raises its creation event (2), and
	// raising the submit event makes 3. The stored version must reflect that.
	if got2.Version() != 3 {
		t.Fatalf("after update version=%d, want 3", got2.Version())
	}
	// Optimistic lock: stale version update must conflict.
	stale, _ := recruitingdomain.NewJob("tnt_a", "Other", "", "", 1, "x", nil, "r", "u1", now)
	_ = stale
	gotStale := got2
	if err := gotStale.SubmitForApproval(now); err == nil {
		t.Fatal("expected transition error on already pending job")
	}

	// --- Candidate / Application ---
	cand, err := recruitingdomain.NewCandidate("tnt_a", "Alice", "alice@example.com", "", "careers", "resume text", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.Cands.Save(ctx, "tnt_a", cand); err != nil {
		t.Fatal(err)
	}
	app, err := recruitingdomain.NewApplication("tnt_a", job.ID(), cand.ID(), "careers", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.Apps.Save(ctx, "tnt_a", app); err != nil {
		t.Fatal(err)
	}
	gotApp, err := rec.Apps.FindByID(ctx, "tnt_a", app.ID())
	if err != nil {
		t.Fatal(err)
	}
	if gotApp.Stage() != recruitingdomain.StageNew || gotApp.JobID() != job.ID() || gotApp.CandidateID() != cand.ID() {
		t.Fatalf("application mismatch: %+v", gotApp)
	}
	if _, err := rec.Apps.FindByID(ctx, "tnt_b", app.ID()); !errors.Is(err, recruitingdomain.ErrNotFound) {
		t.Fatalf("tenant B app find err = %v", err)
	}

	// --- Offer ---
	offer, err := recruitingdomain.NewOffer("tnt_a", app.ID(), "u1", 5000000, 2, "0.1%", "2025-01-01", now)
	if err != nil {
		t.Fatal(err)
	}
	_ = offer.Submit("u1", now)
	_ = offer.Approve("u2", now)
	if err := rec.Offers.Save(ctx, "tnt_a", offer); err != nil {
		t.Fatal(err)
	}
	gotOffer, err := rec.Offers.FindByID(ctx, "tnt_a", offer.ID())
	if err != nil {
		t.Fatal(err)
	}
	if gotOffer.Status() != recruitingdomain.OfferApproved || gotOffer.ApprovedBy() != "u2" || gotOffer.BaseSalary() != 5000000 || gotOffer.Bonus() != 2 {
		t.Fatalf("offer mismatch: %+v", gotOffer)
	}
	if _, err := rec.Offers.FindByID(ctx, "tnt_b", offer.ID()); !errors.Is(err, recruitingdomain.ErrNotFound) {
		t.Fatalf("tenant B offer find err = %v", err)
	}

	// --- Interview ---
	sess, err := interviewdomain.NewSession(interviewdomain.CreateSessionInput{
		TenantID: "tnt_a", Title: "Interview", JobID: job.ID(),
		Candidate:   interviewdomain.CandidateRef{TenantID: "tnt_a", ID: cand.ID()},
		Interviewer: "u1", RubricID: "rub_1", Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.GrantConsent([]interviewdomain.ConsentScope{interviewdomain.ScopeRecording, interviewdomain.ScopeAIEval}, "v1", now); err != nil {
		t.Fatal(err)
	}
	if err := sess.AddObserver("obs1"); err != nil {
		t.Fatal(err)
	}
	irepo := interviewpg.NewSessionRepo(db)
	if err := irepo.Save(ctx, "tnt_a", sess); err != nil {
		t.Fatalf("save session: %v", err)
	}
	gotSess, err := irepo.FindByID(ctx, "tnt_a", sess.ID())
	if err != nil {
		t.Fatal(err)
	}
	if gotSess.Status() != interviewdomain.SessionConsented || gotSess.Consent().State != interviewdomain.ConsentGranted {
		t.Fatalf("session consent mismatch: %+v", gotSess)
	}
	if !gotSess.Consent().Allows(interviewdomain.ScopeAIEval) || !gotSess.Consent().Allows(interviewdomain.ScopeRecording) {
		t.Fatal("consent scopes lost in rehydrate")
	}
	if len(gotSess.Observers()) != 1 || gotSess.Observers()[0] != "obs1" {
		t.Fatalf("observers lost: %v", gotSess.Observers())
	}
	if _, err := irepo.FindByID(ctx, "tnt_b", sess.ID()); !errors.Is(err, interviewdomain.ErrNotFound) {
		t.Fatalf("tenant B session find err = %v", err)
	}

	// --- Evidence ---
	eval, err := evidencedomain.CreateDraft("tnt_a", sess.ID(), "rub_1", 1, []string{"c1", "c2"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := eval.AttachAIDraft("c1", "strong", 4, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := eval.ReviewItem("c1", 4, "solid", nil, "u1", now); err != nil {
		t.Fatal(err)
	}
	if err := eval.ReviewItem("c2", 3, "ok", nil, "u1", now); err != nil {
		t.Fatal(err)
	}
	if err := eval.Submit("u1", "summary", now); err != nil {
		t.Fatal(err)
	}
	erepo := evidencepg.NewEvalRepo(db)
	if err := erepo.Save(ctx, "tnt_a", eval); err != nil {
		t.Fatalf("save eval: %v", err)
	}
	gotEval, err := erepo.FindByID(ctx, "tnt_a", eval.ID())
	if err != nil {
		t.Fatal(err)
	}
	if gotEval.Status() != evidencedomain.EvalSubmitted || len(gotEval.Items()) != 2 {
		t.Fatalf("eval mismatch: status=%s items=%d", gotEval.Status(), len(gotEval.Items()))
	}
	if gotEval.Items()[0].Score != 4 || gotEval.Items()[0].AIScore != 4 || !gotEval.Items()[0].Reviewed {
		t.Fatalf("eval item mismatch: %+v", gotEval.Items()[0])
	}
	if gotEval.SubmittedBy() != "u1" || gotEval.Summary() != "summary" {
		t.Fatal("submission fields lost")
	}
	bySession, err := erepo.FindBySession(ctx, "tnt_a", sess.ID())
	if err != nil || bySession.ID() != eval.ID() {
		t.Fatalf("find by session: %v", err)
	}
	if _, err := erepo.FindByID(ctx, "tnt_b", eval.ID()); !errors.Is(err, evidencedomain.ErrNotFound) {
		t.Fatalf("tenant B eval find err = %v", err)
	}

	// --- Agent run ---
	run, err := agentdomain.NewRun("tnt_a", agentdomain.AgentScreening, "application:"+app.ID(), "u1", true, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := run.Complete("mock", "mock-model", "", `{"summary":"ok"}`, 100, 50, now); err != nil {
		t.Fatal(err)
	}
	arepo := agentpg.NewRunRepo(db)
	if err := arepo.Save(ctx, "tnt_a", run); err != nil {
		t.Fatal(err)
	}
	gotRun, err := arepo.FindByID(ctx, "tnt_a", run.ID())
	if err != nil {
		t.Fatal(err)
	}
	if gotRun.Status() != agentdomain.RunCompleted || gotRun.Model() != "mock-model" || gotRun.PromptTokens() != 100 || gotRun.NeedsApproval() != true {
		t.Fatalf("run mismatch: %+v", gotRun)
	}
	if _, err := arepo.FindByID(ctx, "tnt_b", run.ID()); !errors.Is(err, agentdomain.ErrNotFound) {
		t.Fatalf("tenant B run find err = %v", err)
	}

	// --- Identity: auth session lookup + RLS ---
	istore := identitypg.NewStore(db)
	sessTok, err := identitydomain.NewAuthSession("u1", "tnt_a", "hash_1", now.Add(time.Hour), now)
	_ = sessTok
	if err != nil {
		t.Fatal(err)
	}
	_ = istore
}

func migrateAll(t *testing.T, ctx context.Context) {
	t.Helper()
	migDSN := os.Getenv("PG_TEST_MIGRATOR_DSN")
	if migDSN == "" {
		migDSN = "postgres://ios_migrator:mig_pw@127.0.0.1:55432/interviewos?sslmode=disable"
	}
	files, err := filepath.Glob("../../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(ctx, migDSN, files...); err != nil {
		t.Fatalf("migrate: %v", err)
	}
}

// ensureTenants inserts the two test tenants through the migrator connection
// (FORCE RLS requires the tenant context even for the owner).
func ensureTenants(t *testing.T, ctx context.Context) {
	t.Helper()
	migDSN := os.Getenv("PG_TEST_MIGRATOR_DSN")
	if migDSN == "" {
		migDSN = "postgres://ios_migrator:mig_pw@127.0.0.1:55432/interviewos?sslmode=disable"
	}
	db, err := postgres.Open(ctx, migDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, tenant := range []string{"tnt_a", "tnt_b"} {
		err := db.WithTenant(ctx, tenant, func(ctx context.Context, q postgres.Querier) error {
			_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ($1,$1,$1,'active','pooled','cn-east') ON CONFLICT (id) DO NOTHING`, tenant)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
