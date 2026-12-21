//go:build pgtest

package postgres

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	domain "github.com/anrror/Hiring/go/internal/evidence/domain"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
)

const (
	evalAppDSN = "postgres://ios_app:app_pw@127.0.0.1:55432/interviewos?sslmode=disable"
	evalMigDSN = "postgres://ios_migrator:mig_pw@127.0.0.1:55432/interviewos?sslmode=disable"
)

// TestEvaluationUniqueSessionPostgres verifies the durable invariant: a
// session has at most one live scorecard (migration 0020), the adapter maps the
// unique violation to ErrEvaluationExists, updates to the same aggregate still
// work, and a purge frees the session for a new draft.
func TestEvaluationUniqueSessionPostgres(t *testing.T) {
	ctx := context.Background()
	files, err := filepath.Glob("../../../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := pgadapter.Migrate(ctx, evalMigDSN, files...); err != nil {
		t.Fatal(err)
	}
	app, err := pgadapter.Open(ctx, evalAppDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	owner, err := pgadapter.Open(ctx, evalMigDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	const tenant = "tnt_eval_unique_pg"
	if err := owner.WithTenant(ctx, tenant, func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ($1,$1,$1,'active','pooled','cn-east') ON CONFLICT (id) DO NOTHING`, tenant)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	repo := NewEvalRepo(app)
	now := time.Now().UTC()
	sessionID := "int_unique_" + now.Format("150405.000000")
	first, err := domain.CreateDraft(tenant, sessionID, "rub_1", 1, []string{"c1", "c2"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, tenant, first); err != nil {
		t.Fatalf("save first: %v", err)
	}
	// A second aggregate for the same session is refused by the unique index.
	second, err := domain.CreateDraft(tenant, sessionID, "rub_1", 1, []string{"c1"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, tenant, second); !errors.Is(err, domain.ErrEvaluationExists) {
		t.Fatalf("second save err = %v, want ErrEvaluationExists", err)
	}
	// The first scorecard is still the only row and is intact.
	got, err := repo.FindBySession(ctx, tenant, sessionID)
	if err != nil || got.ID() != first.ID() {
		t.Fatalf("find by session = %v, %v", got, err)
	}
	if len(second.Items()) != 1 || second.ID() == first.ID() {
		t.Fatal("fixture is not a distinct second aggregate")
	}
	// Updating the same aggregate still works (version increments).
	if err := first.ReviewItem("c1", 4, "ok", nil, "u1", now); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, tenant, first); err != nil {
		t.Fatalf("update same aggregate: %v", err)
	}
	// Purge frees the session; a new draft can be saved.
	if n, err := repo.DeleteBySession(ctx, tenant, sessionID); err != nil || n != 1 {
		t.Fatalf("purge = %d, %v", n, err)
	}
	third, err := domain.CreateDraft(tenant, sessionID, "rub_1", 1, []string{"c1"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, tenant, third); err != nil {
		t.Fatalf("save after purge: %v", err)
	}
	// Cross-tenant isolation still holds: tenant B sees nothing of tenant A.
	if rows, err := repo.FindBySession(ctx, "tnt_eval_unique_other", sessionID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-tenant find = %v", rows)
	}
}
