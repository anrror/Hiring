//go:build pgtest

package integration

import (
	"context"
	"path/filepath"
	"testing"

	agentpg "github.com/anrror/Hiring/go/internal/agent/adapters/postgres"
	agentapp "github.com/anrror/Hiring/go/internal/agent/application"
	agentdomain "github.com/anrror/Hiring/go/internal/agent/domain"
	auditapp "github.com/anrror/Hiring/go/internal/audit/application"
	evidencepg "github.com/anrror/Hiring/go/internal/evidence/adapters/postgres"
	evidenceapp "github.com/anrror/Hiring/go/internal/evidence/application"
	identitypg "github.com/anrror/Hiring/go/internal/identity/adapters/postgres"
	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	interviewpg "github.com/anrror/Hiring/go/internal/interview/adapters/postgres"
	interviewapp "github.com/anrror/Hiring/go/internal/interview/application"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
	"github.com/anrror/Hiring/go/internal/platform/outbox"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
	recruitingpg "github.com/anrror/Hiring/go/internal/recruiting/adapters/postgres"
	recruitingapp "github.com/anrror/Hiring/go/internal/recruiting/application"
	recruitingdomain "github.com/anrror/Hiring/go/internal/recruiting/domain"
)

// TestPostgresBackedHiringFlow wires the real PostgreSQL repositories into the
// same application services and runs the end-to-end hiring flow. It verifies
// that the PG adapters satisfy the domain ports and that tenant isolation holds
// at the application level (not just in raw SQL).
func TestPostgresBackedHiringFlow(t *testing.T) {
	ctx := context.Background()
	dsn := appDSNForTest()
	db, err := postgres.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	clk := clock.System{}
	recRepos := recruitingpg.NewRepos(db)
	downstream := events.NewMemoryBus()
	pub := outbox.NewPublisher(outbox.NewMemoryStore(), downstream.Publish, true)
	rec := recruitingapp.NewService(recruitingapp.Options{
		Jobs: recRepos.Jobs, Cands: recRepos.Cands, Apps: recRepos.Apps, Offers: recRepos.Offers, Bus: pub, Clock: clk,
	})
	sessionRepo := interviewpg.NewSessionRepo(db)
	interview := interviewapp.NewService(interviewapp.Options{Repo: sessionRepo, Transcripts: interviewpg.NewTranscriptRepo(db), Rubrics: interviewpg.NewRubricRepo(db), Bus: pub, Clock: clk})
	evalRepo := evidencepg.NewEvalRepo(db)
	evidence := evidenceapp.NewService(evidenceapp.Options{Repo: evalRepo, Bus: pub, Clock: clk, Consent: newSessionConsent(interview), Transcript: newSessionTranscript(interview), Rubric: newSessionRubric(interview), Sessions: newSessionAccess(interview)})
	agent := agentapp.NewService(agentpg.NewRunRepo(db), pub, clk)
	audit := auditapp.NewService(auditapp.NewMemoryRepo(), clk)
	ident := identityapp.NewService(identitypg.NewStore(db), identityapp.SimpleHasher{}, clk)
	_ = ident
	downstream.Subscribe("*", func(ctx context.Context, env events.Envelope) error {
		return audit.Record(ctx, env.TenantID, "system", "system", env.Name, "entity", "", nil)
	})

	recCtx := ContextFor("pg-recruiter", "tnt_a", string(auth.RoleRecruiter))
	admCtx := ContextFor("pg-admin", "tnt_a", string(auth.RoleAdmin))

	job, err := rec.CreateJob(recCtx, recruitingapp.CreateJobRequest{Title: "PG Backend", Headcount: 1, JD: "Build APIs", RubricID: "rub_pg", Requirements: []string{"Go"}})
	if err != nil {
		t.Fatalf("create job: %v", err)
	}
	if err := rec.SubmitJob(recCtx, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := rec.ApproveJob(admCtx, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := rec.PublishJob(recCtx, job.ID); err != nil {
		t.Fatal(err)
	}
	app, err := rec.CreateApplication(recCtx, recruitingapp.CreateApplicationRequest{JobID: job.ID, CandidateName: "PG Alice", CandidateEmail: "pg-alice@example.com", Source: "careers"})
	if err != nil {
		t.Fatalf("create app: %v", err)
	}
	for _, stage := range []string{"screening", "interview", "offer"} {
		if _, err := rec.MoveApplication(recCtx, app.ID, recruitingdomain.Stage(stage)); err != nil {
			t.Fatalf("move %s: %v", stage, err)
		}
	}
	offer, err := rec.CreateOffer(recCtx, recruitingapp.CreateOfferRequest{ApplicationID: app.ID, BaseSalaryFen: 5000000, BonusMonths: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.SubmitOffer(recCtx, offer.ID); err != nil {
		t.Fatal(err)
	}
	if err := rec.ApproveOffer(admCtx, offer.ID); err != nil {
		t.Fatal(err)
	}
	if err := rec.SendOffer(recCtx, offer.ID); err != nil {
		t.Fatal(err)
	}
	if err := rec.AcceptOffer(recCtx, offer.ID); err != nil {
		t.Fatal(err)
	}
	appAfter, err := rec.GetApplicationForTest(recCtx, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if appAfter.Stage != "hired" {
		t.Fatalf("application stage = %s, want hired", appAfter.Stage)
	}

	rubric, err := interview.CreateRubric(admCtx, standardRubricRequest())
	if err != nil {
		t.Fatalf("seed rubric: %v", err)
	}
	sess, err := interview.CreateSession(recCtx, interviewapp.CreateSessionRequest{JobID: job.ID, CandidateID: app.CandidateID, Title: "PG Interview", RubricID: rubric.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := interview.GrantConsent(recCtx, sess.ID, []string{"recording", "transcribe", "ai_evaluate"}, "v1"); err != nil {
		t.Fatal(err)
	}
	eval, err := evidence.CreateDraft(recCtx, evidenceapp.CreateDraftRequest{SessionID: sess.ID, RubricID: rubric.ID, RubricVersion: 1, CompetencyIDs: []string{"c1", "c2"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := evidence.ReviewItem(recCtx, eval.ID, "c1", 4, "solid", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := evidence.ReviewItem(recCtx, eval.ID, "c2", 5, "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := evidence.Submit(recCtx, eval.ID, "strong"); err != nil {
		t.Fatal(err)
	}

	// Cross-tenant run in PG-backed services must fail as not found.
	recCtxB := ContextFor("pg-recruiter-b", "tnt_b", string(auth.RoleRecruiter))
	if _, err := interview.GrantConsent(recCtxB, sess.ID, []string{"recording"}, "v1"); err == nil {
		t.Fatal("tenant B must not consent tenant A session (PG-backed)")
	}
	if _, err := rec.MoveApplication(recCtxB, app.ID, recruitingdomain.StageRejected); err == nil {
		t.Fatal("tenant B must not move tenant A application (PG-backed)")
	}

	// Agent run approval gate on PG.
	run, err := agent.StartRun(recCtx, agentdomain.AgentReview, "session:"+sess.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agent.CompleteRun(recCtx, run.ID, "mock", "mock", "", "{}", 10, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Decide(recCtx, run.ID, true); err == nil {
		t.Fatal("requester must not approve own run")
	}
}

// fix accidental variable typo below in a separate edit; kept for compile safety.
func appDSNForTest() string {
	return "postgres://ios_app:app_pw@127.0.0.1:55432/interviewos?sslmode=disable"
}

func migDSNForTest() string {
	return "postgres://ios_migrator:mig_pw@127.0.0.1:55432/interviewos?sslmode=disable"
}

// migrateAllForTest applies all SQL migrations before a PG-backed test runs.
func migrateAllForTest(t *testing.T, ctx context.Context) {
	t.Helper()
	files, err := filepath.Glob("../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(ctx, "postgres://ios_migrator:mig_pw@127.0.0.1:55432/interviewos?sslmode=disable", files...); err != nil {
		t.Fatal(err)
	}
}
