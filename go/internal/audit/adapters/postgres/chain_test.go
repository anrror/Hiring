//go:build pgtest

package postgres

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	auditapp "github.com/anrror/Hiring/go/internal/audit/application"
	auditdomain "github.com/anrror/Hiring/go/internal/audit/domain"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

const (
	appDSN = "postgres://ios_app:app_pw@127.0.0.1:55432/interviewos?sslmode=disable"
	migDSN = "postgres://ios_migrator:mig_pw@127.0.0.1:55432/interviewos?sslmode=disable"
)

// TestAuditChainUnderConcurrency appends many entries concurrently through
// separate repository/service instances (simulating replicas). The per-tenant
// advisory lock in a transaction must prevent a forked chain.
func TestAuditChainUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	files, err := filepath.Glob("../../../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := pgadapter.Migrate(ctx, migDSN, files...); err != nil {
		t.Fatal(err)
	}
	mig, err := pgadapter.Open(ctx, migDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer mig.Close()
	if err := mig.WithTenant(ctx, "tnt_chain", func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ('tnt_chain','tnt_chain','Chain','active','pooled','cn-east') ON CONFLICT (id) DO NOTHING`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	app, err := pgadapter.Open(ctx, appDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	// audit_logs is append-only for the app role; clean up with the owner role
	// (still tenant-scoped because of FORCE RLS).
	if err := mig.WithTenant(ctx, "tnt_chain", func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, "DELETE FROM audit_logs WHERE tenant_id='tnt_chain'")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	repo := NewRepo(app)
	svc := auditapp.NewService(repo, clock.System{})

	const workers, perWorker = 4, 5
	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				if err := svc.Record(ctx, "tnt_chain", auditdomain.ActorSystem, "s", "test.chain", "e", "1", map[string]any{"w": w, "i": i}); err != nil {
					errs <- err
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("record failed: %v", err)
	}

	// Verify the full chain through the service (window = all entries).
	rows, err := svc.List(adminCtxFor(t, "tnt_chain"), 500)
	if err != nil {
		t.Fatalf("list/verify: %v", err)
	}
	if len(rows) < workers*perWorker {
		t.Fatalf("rows = %d, want >= %d", len(rows), workers*perWorker)
	}
	for i := 1; i < len(rows); i++ {
		if rows[i].PrevHash != rows[i-1].Hash {
			t.Fatalf("chain forked at %d", i)
		}
	}
}

func adminCtxFor(t *testing.T, tenantID string) context.Context {
	t.Helper()
	ctx := context.Background()
	ctx = auth.With(ctx, auth.Principal{UserID: "auditor", TenantID: tenant.ID(tenantID), Role: auth.RoleAuditor})
	return tenant.With(ctx, tenant.ID(tenantID))
}
