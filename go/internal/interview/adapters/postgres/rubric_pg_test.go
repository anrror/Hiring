//go:build pgtest

package postgres

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/interview/domain"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
)

const (
	rubricAppDSN = "postgres://ios_app:app_pw@127.0.0.1:55432/interviewos?sslmode=disable"
	rubricMigDSN = "postgres://ios_migrator:mig_pw@127.0.0.1:55432/interviewos?sslmode=disable"
)

func rubricAnchors() map[int]string {
	return map[int]string{1: "poor", 2: "weak", 3: "ok", 4: "good", 5: "excellent"}
}

// TestRubricRepoPostgres verifies rubric persistence: create, read, append-only
// versions, optimistic locking and tenant isolation on real PostgreSQL.
func TestRubricRepoPostgres(t *testing.T) {
	ctx := context.Background()
	files, err := filepath.Glob("../../../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := pgadapter.Migrate(ctx, rubricMigDSN, files...); err != nil {
		t.Fatal(err)
	}
	app, err := pgadapter.Open(ctx, rubricAppDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	owner, err := pgadapter.Open(ctx, rubricMigDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	const tenant = "tnt_rubric_pg"
	if err := owner.WithTenant(ctx, tenant, func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ($1,$1,$1,'active','pooled','cn-east') ON CONFLICT (id) DO NOTHING`, tenant)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	repo := NewRubricRepo(app)
	now := time.Now().UTC()
	rub, err := domain.NewRubric(tenant, "Backend rubric", "desc", []domain.Competency{
		{ID: "c1", Name: "Coding", Anchors: rubricAnchors()},
	}, "u1", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, tenant, rub); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := repo.FindByID(ctx, tenant, rub.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.Name() != "Backend rubric" || len(got.Versions()) != 1 || got.CurrentVersion().Version != 1 {
		t.Fatalf("loaded rubric = %+v", got)
	}
	if len(got.CurrentVersion().Competencies) != 1 || got.CurrentVersion().Competencies[0].ID != "c1" {
		t.Fatalf("competencies not round-tripped: %+v", got.CurrentVersion().Competencies)
	}
	if got.CurrentVersion().Competencies[0].Anchors[5] != "excellent" {
		t.Fatalf("anchors not round-tripped: %+v", got.CurrentVersion().Competencies[0].Anchors)
	}
	// Append a second immutable version.
	if _, err := got.AddVersion([]domain.Competency{
		{ID: "c1", Name: "Coding", Anchors: rubricAnchors()},
		{ID: "c2", Name: "Design", Anchors: rubricAnchors()},
	}, "u2", now); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, tenant, got); err != nil {
		t.Fatalf("save v2: %v", err)
	}
	got2, err := repo.FindByID(ctx, tenant, rub.ID())
	if err != nil {
		t.Fatal(err)
	}
	if len(got2.Versions()) != 2 || got2.CurrentVersion().Version != 2 {
		t.Fatalf("versions = %d current=%d", len(got2.Versions()), got2.CurrentVersion().Version)
	}
	if len(got2.Versions()[0].Competencies) != 1 {
		t.Fatalf("version 1 was mutated: %+v", got2.Versions()[0].Competencies)
	}
	// A stale aggregate (base version 1) cannot be saved over version 2.
	stale, err := domain.NewRubric(tenant, "Backend rubric", "desc", []domain.Competency{
		{ID: "c1", Name: "Coding", Anchors: rubricAnchors()},
	}, "u1", now)
	if err != nil {
		t.Fatal(err)
	}
	stale2 := domain.RehydrateRubric(stale.ID(), tenant, stale.Name(), stale.Description(), stale.Versions(), 1, now, now)
	// Force the same id as the stored rubric but an outdated version.
	stale3 := domain.RehydrateRubric(rub.ID(), tenant, "Backend rubric", "desc", got.Versions()[:1], 1, now, now)
	if _, err := stale3.AddVersion([]domain.Competency{
		{ID: "c1", Name: "Coding", Anchors: rubricAnchors()},
		{ID: "c9", Name: "New", Anchors: rubricAnchors()},
	}, "u3", now); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, tenant, stale3); !errors.Is(err, domain.ErrVersionConflict) {
		t.Fatalf("stale save err = %v, want ErrVersionConflict", err)
	}
	_ = stale2
	// Cross-tenant read is not found.
	if _, err := repo.FindByID(ctx, "tnt_rubric_other", rub.ID()); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-tenant read err = %v", err)
	}
	// Cross-tenant list yields none.
	rows, err := repo.List(ctx, "tnt_rubric_other", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("cross-tenant list returned %d rows", len(rows))
	}
	// List for the owning tenant returns the rubric.
	rows, err = repo.List(ctx, tenant, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) < 1 {
		t.Fatal("owning tenant list empty")
	}
}
