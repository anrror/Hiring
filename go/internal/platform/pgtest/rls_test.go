//go:build pgtest

package pgtest

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	appDSN  = "postgres://ios_app:app_pw@127.0.0.1:55432/interviewos?sslmode=disable"
	migDSN  = "postgres://ios_migrator:mig_pw@127.0.0.1:55432/interviewos?sslmode=disable"
	rootDSN = "postgres://postgres@127.0.0.1:55432/postgres?sslmode=disable"
)

// TestRLSTenantIsolation runs the migration as the owner role, then exercises
// the tenant-scoped tables as the non-owner application role. It is the
// executable proof for the RLS policy and grant rules in migrations/0001.
func TestRLSTenantIsolation(t *testing.T) {
	ctx := context.Background()
	setupRolesAndDB(t, ctx)
	applyMigration(t, ctx)

	app := connect(t, ctx, appDSN)
	mig := connect(t, ctx, migDSN)

	// Seed both tenants. FORCE RLS applies to the owner as well, so each insert
	// must set the tenant-local context in its transaction. This is intentional:
	// seed/migration jobs go through the same guarded path as the application.
	type seed struct{ tenant, jobID string }
	for _, s := range []seed{{"tnt_a", "job_a"}, {"tnt_b", "job_b"}} {
		tx, err := mig.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", s.tenant); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, "INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ($1,$1,$1,'active','pooled','cn-east') ON CONFLICT (id) DO NOTHING", s.tenant); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, "INSERT INTO jobs (id, tenant_id, title, headcount, status, created_by, rubric_id, jd) VALUES ($1,$2,$3,1,'draft','u1','r1','jd') ON CONFLICT (id) DO NOTHING", s.jobID, s.tenant, "Job "+s.tenant); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}

	// 1. No app.tenant_id set: fail closed, zero rows.
	rows, err := app.Query(ctx, "SELECT id FROM jobs")
	if err != nil {
		t.Fatalf("query without tenant: %v", err)
	}
	count := 0
	for rows.Next() {
		count++
	}
	rows.Close()
	if count != 0 {
		t.Fatalf("without tenant context saw %d jobs, want 0", count)
	}

	// 2. Tenant A sees only its job.
	tx, err := app.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', 'tnt_a', true)"); err != nil {
		t.Fatal(err)
	}
	rows, err = tx.Query(ctx, "SELECT id FROM jobs ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	hasA, hasB := false, false
	for _, id := range ids {
		if id == "job_a" {
			hasA = true
		}
		if id == "job_b" {
			hasB = true
		}
	}
	if !hasA || hasB {
		t.Fatalf("tenant A saw %v; expected job_a and never job_b", ids)
	}
	_ = tx.Rollback(ctx)

	// 3. Tenant A cannot read tenant B's row by id.
	tx, err = app.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', 'tnt_a', true)"); err != nil {
		t.Fatal(err)
	}
	rows, err = tx.Query(ctx, "SELECT id FROM jobs WHERE id = 'job_b'")
	if err != nil {
		t.Fatal(err)
	}
	count = 0
	for rows.Next() {
		count++
	}
	rows.Close()
	if count != 0 {
		t.Fatalf("tenant A read tenant B row")
	}
	_ = tx.Rollback(ctx)

	// 4. Tenant A cannot insert a row for tenant B (WITH CHECK).
	tx, err = app.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', 'tnt_a', true)"); err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(ctx, "INSERT INTO jobs (id, tenant_id, title, headcount, status, created_by) VALUES ('job_x', 'tnt_b', 'X', 1, 'draft', 'u1')")
	if err == nil {
		t.Fatal("tenant A inserted a row for tenant B; WITH CHECK did not apply")
	}
	_ = tx.Rollback(ctx)

	// 5. Tenant context is transaction-local: after rollback the next transaction
	// must not inherit tnt_a.
	tx, err = app.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows, err = tx.Query(ctx, "SELECT id FROM jobs")
	if err != nil {
		t.Fatal(err)
	}
	count = 0
	for rows.Next() {
		count++
	}
	rows.Close()
	if count != 0 {
		t.Fatalf("tenant context leaked across transaction: saw %d rows", count)
	}
	_ = tx.Rollback(ctx)

	// 6. App role cannot bypass RLS by switching to the owner role or by being
	// the table owner.
	if _, err := app.Exec(ctx, "SET ROLE ios_migrator"); err == nil {
		t.Fatal("ios_app could SET ROLE ios_migrator")
	}

	// 7. Audit table rejects UPDATE/DELETE for the app role.
	tx, err = app.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', 'tnt_a', true)"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO audit_logs (id, tenant_id, actor_type, action, prev_hash, hash, occurred_at) VALUES ('a1','tnt_a','user','x','','h', now())"); err != nil {
		t.Fatalf("app insert audit: %v", err)
	}
	if _, err := tx.Exec(ctx, "UPDATE audit_logs SET action = 'tampered' WHERE id = 'a1'"); err == nil {
		t.Fatal("app role updated audit_logs")
	}
	if _, err := tx.Exec(ctx, "DELETE FROM audit_logs WHERE id = 'a1'"); err == nil {
		t.Fatal("app role deleted audit_logs")
	}
	_ = tx.Rollback(ctx)

	// 8. Check role attributes: ios_app must not have BYPASSRLS and must not own
	// tenant tables.
	rows, err = app.Query(ctx, "SELECT rolbypassrls FROM pg_roles WHERE rolname = current_user")
	if err != nil {
		t.Fatal(err)
	}
	var bypass bool
	for rows.Next() {
		if err := rows.Scan(&bypass); err != nil {
			t.Fatal(err)
		}
	}
	rows.Close()
	if bypass {
		t.Fatal("ios_app has BYPASSRLS")
	}
	rows, err = app.Query(ctx, "SELECT count(*) FROM pg_tables WHERE schemaname='public' AND tableowner='ios_app'")
	if err != nil {
		t.Fatal(err)
	}
	var owned int
	for rows.Next() {
		if err := rows.Scan(&owned); err != nil {
			t.Fatal(err)
		}
	}
	rows.Close()
	if owned != 0 {
		t.Fatalf("ios_app owns %d tables, want 0", owned)
	}

	_ = rootDSN
}

func connect(t *testing.T, ctx context.Context, dsn string) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	return pool
}

func setupRolesAndDB(t *testing.T, ctx context.Context) {
	t.Helper()
	// Assumes roles/database already created by the test runner script. We only
	// verify connectivity here.
	_ = ctx
}

func applyMigration(t *testing.T, ctx context.Context) {
	t.Helper()
	// Use the real migration runner over every migration, not a raw replay of
	// 0001. Replaying 0001 directly bypasses the schema_migrations journal and
	// re-runs its blanket "GRANT ... ON ALL TABLES", which re-grants write
	// privileges on tables created by later migrations (audit_logs, plans) and
	// breaks the append-only / read-only invariants asserted by 0022.
	files, err := filepath.Glob("../../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no migration files found")
	}
	if err := postgres.Migrate(ctx, migDSN, files...); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
}
