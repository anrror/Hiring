//go:build pgtest

package pgtest

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/postgres"
	recruitingpg "github.com/anrror/Hiring/go/internal/recruiting/adapters/postgres"
	recruitingdomain "github.com/anrror/Hiring/go/internal/recruiting/domain"
	tenantpg "github.com/anrror/Hiring/go/internal/tenant/adapters/postgres"
	"github.com/jackc/pgx/v5"
)

func pgtestMigDSN() string {
	if dsn := os.Getenv("PG_TEST_MIGRATOR_DSN"); dsn != "" {
		return dsn
	}
	return "postgres://ios_migrator:mig_pw@127.0.0.1:55432/interviewos?sslmode=disable"
}

func ensureNamedTenant(t *testing.T, ctx context.Context, id string) {
	t.Helper()
	db, err := postgres.Open(ctx, pgtestMigDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.WithTenant(ctx, id, func(ctx context.Context, q postgres.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ($1,$1,$1,'active','pooled','cn-east') ON CONFLICT (id) DO NOTHING`, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// TestPublicCareersTenantPolicyPostgres verifies migration 0024's narrow public
// tenant policy on real PostgreSQL: setting app.public_tenant_slug exposes only
// the requested tenant row (the other tenant is invisible), resolution by id
// and by slug works, and an unknown tenant is not found. It also verifies the
// recruiting public surfaces: only recruiting jobs are listed, candidate lookup
// by email is tenant-scoped, and public-application consent is append-only.
func TestPublicCareersTenantPolicyPostgres(t *testing.T) {
	ctx := context.Background()
	migrateAll(t, ctx)
	ensureNamedTenant(t, ctx, "tnt_pub")
	ensureNamedTenant(t, ctx, "tnt_pub_other")
	db, err := postgres.Open(ctx, appDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	repo := tenantpg.NewRepo(db)
	// Resolve by id and by slug: both find exactly the requested tenant.
	loaded, err := repo.PublicFind(ctx, "tnt_pub")
	if err != nil || loaded == nil || loaded.Tenant.ID() != "tnt_pub" {
		t.Fatalf("public find by id: %+v %v", loaded, err)
	}
	loaded, err = repo.PublicFind(ctx, "tnt_pub_other")
	if err != nil || loaded == nil || loaded.Tenant.ID() != "tnt_pub_other" {
		t.Fatalf("public find by slug: %+v %v", loaded, err)
	}
	if loaded, err := repo.PublicFind(ctx, "no-such-tenant"); err == nil || loaded != nil {
		t.Fatalf("unknown public tenant resolved: %+v %v", loaded, err)
	}
	// Under the public setting the requested tenant is visible and the other
	// tenant is not: the policy does not grant a listing.
	if err := db.WithTx(ctx, func(ctx context.Context, q postgres.Querier, _ pgx.Tx) error {
		if _, err := q.Exec(ctx, "SELECT set_config('app.public_tenant_slug', $1, true)", "tnt_pub"); err != nil {
			return err
		}
		var own, other int
		if err := q.QueryRow(ctx, `SELECT count(*) FILTER (WHERE id='tnt_pub'), count(*) FILTER (WHERE id='tnt_pub_other') FROM tenants`).Scan(&own, &other); err != nil {
			return err
		}
		if own != 1 || other != 0 {
			return fmt.Errorf("public tenant visibility own=%d other=%d, want 1/0", own, other)
		}
		return nil
	}); err != nil {
		t.Fatalf("public tenant policy: %v", err)
	}

	// Recruiting public listing exposes only recruiting jobs; a draft job is
	// excluded. Clean any rows left by an earlier run for a deterministic count.
	if err := db.WithTenant(ctx, "tnt_pub", func(ctx context.Context, q postgres.Querier) error {
		for _, stmt := range []string{
			"DELETE FROM applicant_consents WHERE tenant_id='tnt_pub'",
			"DELETE FROM applications WHERE tenant_id='tnt_pub'",
			"DELETE FROM candidates WHERE tenant_id='tnt_pub'",
			"DELETE FROM jobs WHERE tenant_id='tnt_pub'",
		} {
			if _, err := q.Exec(ctx, stmt); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rec := recruitingpg.NewRepos(db)
	now := time.Now().UTC()
	openJob, err := recruitingdomain.NewJob("tnt_pub", "Public Role", "Eng", "Remote", 1, "JD", []string{"Go"}, "rub_1", "u1", now)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []func() error{
		func() error { return openJob.SubmitForApproval(now) },
		func() error { return openJob.Approve("adm", now) },
		func() error { return openJob.Publish(now) },
	} {
		if err := step(); err != nil {
			t.Fatalf("job lifecycle: %v", err)
		}
	}
	if err := rec.Jobs.Save(ctx, "tnt_pub", openJob); err != nil {
		t.Fatalf("save recruiting job: %v", err)
	}
	draftJob, _ := recruitingdomain.NewJob("tnt_pub", "Draft Role", "", "", 1, "JD", nil, "rub_1", "u1", now)
	if err := rec.Jobs.Save(ctx, "tnt_pub", draftJob); err != nil {
		t.Fatal(err)
	}
	listed, err := rec.Jobs.ListPublic(ctx, "tnt_pub", 10)
	if err != nil {
		t.Fatalf("list public: %v", err)
	}
	if len(listed) != 1 || listed[0].ID() != openJob.ID() {
		t.Fatalf("public list = %d", len(listed))
	}

	// Candidate lookup by email is tenant-scoped.
	cand, _ := recruitingdomain.NewCandidate("tnt_pub", "Public Candidate", "pub@example.com", "", "careers_page", "resume", now)
	if err := rec.Cands.Save(ctx, "tnt_pub", cand); err != nil {
		t.Fatal(err)
	}
	if found, err := rec.Cands.FindByEmail(ctx, "tnt_pub", "PUB@example.com"); err != nil || found.ID() != cand.ID() {
		t.Fatalf("find candidate by email: %v %v", found, err)
	}
	if _, err := rec.Cands.FindByEmail(ctx, "tnt_pub_other", "pub@example.com"); err == nil {
		t.Fatal("candidate visible from another tenant")
	}

	// Application duplicate lookup and public consent uniqueness.
	app, _ := recruitingdomain.NewPublicApplication("tnt_pub", openJob.ID(), cand.ID(), "careers_page", "v1", now)
	if err := rec.Apps.Save(ctx, "tnt_pub", app); err != nil {
		t.Fatal(err)
	}
	if _, err := rec.Apps.FindByJobCandidate(ctx, "tnt_pub", openJob.ID(), cand.ID()); err != nil {
		t.Fatalf("find application by job/candidate: %v", err)
	}
	if _, err := rec.Apps.FindByJobCandidate(ctx, "tnt_pub_other", openJob.ID(), cand.ID()); err == nil {
		t.Fatal("application visible from another tenant")
	}
	consent, err := recruitingdomain.NewApplicantConsent("tnt_pub", app.ID(), cand.ID(), "v1", "127.0.0.1", "agent", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.Consents.Save(ctx, "tnt_pub", consent); err != nil {
		t.Fatalf("save consent: %v", err)
	}
	dup, _ := recruitingdomain.NewApplicantConsent("tnt_pub", app.ID(), cand.ID(), "v1", "127.0.0.1", "agent", now)
	if err := rec.Consents.Save(ctx, "tnt_pub", dup); err == nil {
		t.Fatal("duplicate consent accepted")
	}
	// The consent row is tenant-scoped: tenant B cannot read tenant A's row.
	var leaked int
	if err := db.WithTenant(ctx, "tnt_pub_other", func(ctx context.Context, q postgres.Querier) error {
		return q.QueryRow(ctx, `SELECT count(*) FROM applicant_consents WHERE application_id=$1`, app.ID()).Scan(&leaked)
	}); err != nil {
		t.Fatal(err)
	}
	if leaked != 0 {
		t.Fatalf("other tenant saw %d consent rows", leaked)
	}
}
