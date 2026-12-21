//go:build pgtest

package postgres

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	memoryapp "github.com/anrror/Hiring/go/internal/memory/application"
	domain "github.com/anrror/Hiring/go/internal/memory/domain"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

const (
	memAppDSN = "postgres://ios_app:app_pw@127.0.0.1:55432/interviewos?sslmode=disable"
	memMigDSN = "postgres://ios_migrator:mig_pw@127.0.0.1:55432/interviewos?sslmode=disable"
)

func memoryCtx(tenantID, userID string, role auth.Role) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID(tenantID))
	return auth.With(ctx, auth.Principal{UserID: userID, TenantID: tenant.ID(tenantID), Role: role})
}

func setupMemoryDB(t *testing.T) *pgadapter.DB {
	t.Helper()
	ctx := context.Background()
	files, err := filepath.Glob("../../../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := pgadapter.Migrate(ctx, memMigDSN, files...); err != nil {
		t.Fatal(err)
	}
	mig, err := pgadapter.Open(ctx, memMigDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer mig.Close()
	for _, id := range []string{"tnt_mem_a", "tnt_mem_b"} {
		if err := mig.WithTenant(ctx, id, func(ctx context.Context, q pgadapter.Querier) error {
			_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ($1,$1,$1,'active','pooled','cn-east') ON CONFLICT (id) DO NOTHING`, id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgadapter.Open(ctx, memAppDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	// Clean previous runs for deterministic assertions.
	for _, id := range []string{"tnt_mem_a", "tnt_mem_b"} {
		if err := db.WithTenant(ctx, id, func(ctx context.Context, q pgadapter.Querier) error {
			_, err := q.Exec(ctx, "DELETE FROM hiring_memory WHERE tenant_id=$1", id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

// TestMemoryPostgresPersistenceAndIsolation verifies migration 0023 on real
// PostgreSQL: create/read/update round trip, optimistic version conflict,
// inactive excluded from active context, and cross-tenant invisibility under RLS.
func TestMemoryPostgresPersistenceAndIsolation(t *testing.T) {
	db := setupMemoryDB(t)
	svc := memoryapp.NewService(NewStore(db), nil)
	ctxA := memoryCtx("tnt_mem_a", "u-a", auth.RoleRecruiter)
	created, err := svc.Create(ctxA, memoryapp.CreateRequest{Kind: "evidence_rule", Title: "证据规则", Content: "没有原话证据不得给分。"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	got, err := svc.Get(ctxA, created.ID)
	if err != nil || got.Title != "证据规则" || got.Kind != "evidence_rule" || !got.Active {
		t.Fatalf("get: %+v %v", got, err)
	}
	// Update title.
	title := "证据规则 v2"
	updated, err := svc.Update(ctxA, created.ID, memoryapp.UpdateRequest{Title: &title})
	if err != nil || updated.Title != "证据规则 v2" {
		t.Fatalf("update: %+v %v", updated, err)
	}
	// Cross-tenant: invisible and not leaked by list.
	ctxB := memoryCtx("tnt_mem_b", "u-b", auth.RoleAdmin)
	if _, err := svc.Get(ctxB, created.ID); err == nil {
		t.Fatal("tenant B read tenant A memory")
	}
	if rows, _ := svc.List(ctxB, 10); len(rows) != 0 {
		t.Fatalf("tenant B listed %d", len(rows))
	}
	// Optimistic conflict: two writers load the same row; the second writer's
	// save must be rejected because its base version is stale.
	repo := NewStore(db)
	first, err := repo.FindByID(context.Background(), "tnt_mem_a", created.ID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := repo.FindByID(context.Background(), "tnt_mem_a", created.ID)
	if err != nil {
		t.Fatal(err)
	}
	inactive := false
	if err := first.Update(nil, nil, &inactive, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(context.Background(), "tnt_mem_a", first); err != nil {
		t.Fatalf("first save: %v", err)
	}
	active := true
	if err := second.Update(nil, nil, &active, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(context.Background(), "tnt_mem_a", second); !errors.Is(err, domain.ErrVersionConflict) {
		t.Fatalf("stale save err = %v, want ErrVersionConflict", err)
	}
	// Inactive entries are excluded from the active prompt context but remain
	// visible to management list.
	activeCtx, err := svc.ListActiveForTenant(context.Background(), "tnt_mem_a", 20)
	if err != nil || len(activeCtx) != 0 {
		t.Fatalf("active context after deactivate = %v, %v", activeCtx, err)
	}
	all, err := svc.List(ctxA, 10)
	if err != nil || len(all) != 1 || all[0].Active {
		t.Fatalf("list after deactivate = %+v, %v", all, err)
	}
}
