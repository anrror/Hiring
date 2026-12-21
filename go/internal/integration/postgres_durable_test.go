//go:build pgtest

package integration

import (
	"context"
	"testing"

	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
	recruitingapp "github.com/anrror/Hiring/go/internal/recruiting/application"
)

const dispatcherDSN = "postgres://ios_outbox_dispatcher:disp_pw@127.0.0.1:55432/interviewos?sslmode=disable"

// TestPostgresDurableOutboxFlow verifies the durable outbox end to end:
// business writes persist events transactionally, the dispatcher drains them
// into consumers (audit), and no event is lost when a publisher is not set to
// auto-drain.
func TestPostgresDurableOutboxFlow(t *testing.T) {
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
	ensureTenantForTest(t, ctx, "tnt_dur")

	sys := NewPostgresSystemDurable(appDB, dispDB, clock.System{}, false)
	rec := ContextFor("dur-rec", "tnt_dur", string(auth.RoleRecruiter))
	adm := ContextFor("dur-adm", "tnt_dur", string(auth.RoleAdmin))

	// Clear any leftover pending rows for this tenant from earlier runs.
	if err := appDB.WithTenant(ctx, "tnt_dur", func(ctx context.Context, q postgres.Querier) error {
		_, err := q.Exec(ctx, "DELETE FROM outbox WHERE tenant_id=$1", "tnt_dur")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	job, err := sys.Recruiting.CreateJob(rec, recruitingapp.CreateJobRequest{Title: "Durable Job", Headcount: 1, JD: "JD", RubricID: "rub_d", Requirements: []string{"Go"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := sys.Recruiting.SubmitJob(rec, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := sys.Recruiting.ApproveJob(adm, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := sys.Recruiting.PublishJob(rec, job.ID); err != nil {
		t.Fatal(err)
	}

	// Without auto-drain the events must be durable rows, not delivered yet.
	var pending int
	if err := appDB.WithTenant(ctx, "tnt_dur", func(ctx context.Context, q postgres.Querier) error {
		return q.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE tenant_id=$1 AND published_at IS NULL", "tnt_dur").Scan(&pending)
	}); err != nil {
		t.Fatal(err)
	}
	if pending == 0 {
		t.Fatal("expected durable pending outbox rows after business writes")
	}

	// Draining delivers them and marks them published.
	if err := sys.Outbox.Drain(ctx, 100); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if err := appDB.WithTenant(ctx, "tnt_dur", func(ctx context.Context, q postgres.Querier) error {
		return q.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE tenant_id=$1 AND published_at IS NULL", "tnt_dur").Scan(&pending)
	}); err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Fatalf("pending after drain = %d, want 0", pending)
	}

	// The audit consumer must have received the events through the drain.
	rows, err := sys.Audit.List(adm, 200)
	if err != nil {
		t.Fatalf("audit list: %v", err)
	}
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.Action] = true
	}
	if !seen["recruiting.job_published"] {
		t.Fatalf("audit missing job_published; seen=%v", seen)
	}
}

func ensureTenantForTest(t *testing.T, ctx context.Context, tenant string) {
	t.Helper()
	mig, err := postgres.Open(ctx, migDSNForTest())
	if err != nil {
		t.Fatal(err)
	}
	defer mig.Close()
	err = mig.WithTenant(ctx, tenant, func(ctx context.Context, q postgres.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ($1,$1,$1,'active','pooled','cn-east') ON CONFLICT (id) DO NOTHING`, tenant)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
