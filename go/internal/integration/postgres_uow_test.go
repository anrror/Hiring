//go:build pgtest

package integration_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	identitypg "github.com/anrror/Hiring/go/internal/identity/adapters/postgres"
	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	"github.com/anrror/Hiring/go/internal/integration"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
	recruitingapp "github.com/anrror/Hiring/go/internal/recruiting/application"
)

// TestUnitOfWorkRollsBackAggregateAndOutbox proves the UnitOfWork's rollback
// half: when the use case returns an error, neither the aggregate row nor its
// outbox event persists.
func TestUnitOfWorkRollsBackAggregateAndOutbox(t *testing.T) {
	ctx := context.Background()
	files, err := filepath.Glob("../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(ctx, pgHTTPMigDSN, files...); err != nil {
		t.Fatal(err)
	}
	mig, err := postgres.Open(ctx, pgHTTPMigDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer mig.Close()
	if err := mig.WithTenant(ctx, "tnt_rollback", func(ctx context.Context, q postgres.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ('tnt_rollback','tnt-rollback','Rollback','active','pooled','cn-east') ON CONFLICT (id) DO NOTHING`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	appDB, err := postgres.Open(ctx, pgHTTPAppDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer appDB.Close()
	dispDB, err := postgres.Open(ctx, "postgres://ios_outbox_dispatcher:disp_pw@127.0.0.1:55432/interviewos?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer dispDB.Close()
	sys := integration.NewPostgresSystemDurable(appDB, dispDB, clock.System{}, false)

	title := "Rollback Probe"
	// Clean prior rows for determinism.
	for _, table := range []string{"outbox", "jobs"} {
		if err := mig.WithTenant(ctx, "tnt_rollback", func(ctx context.Context, q postgres.Querier) error {
			_, err := q.Exec(ctx, "DELETE FROM "+table+" WHERE tenant_id='tnt_rollback'")
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}

	sentinel := errors.New("force rollback after business write")
	err = appDB.RunTenant(ctx, "tnt_rollback", func(txCtx context.Context) error {
		c := auth.With(txCtx, auth.Principal{UserID: "u1", TenantID: "tnt_rollback", Role: auth.RoleRecruiter})
		c = tenant.With(c, tenant.ID("tnt_rollback"))
		if _, err := sys.Recruiting.CreateJob(c, recruitingapp.CreateJobRequest{Title: title, Headcount: 1, JD: "JD", RubricID: "r"}); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want sentinel", err)
	}
	var jobs, outbox int
	if err := mig.WithTenant(ctx, "tnt_rollback", func(ctx context.Context, q postgres.Querier) error {
		if err := q.QueryRow(ctx, "SELECT count(*) FROM jobs WHERE tenant_id='tnt_rollback' AND title=$1", title).Scan(&jobs); err != nil {
			return err
		}
		return q.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE tenant_id='tnt_rollback'").Scan(&outbox)
	}); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatalf("job persisted despite rollback: %d", jobs)
	}
	if outbox != 0 {
		t.Fatalf("outbox event persisted despite rollback: %d", outbox)
	}

	// Sanity: identity PG store is reachable with the production hasher (keeps
	// this test's imports honest and checks the store is usable on the same DB).
	ident := identityapp.NewService(identitypg.NewStore(appDB), identityapp.DefaultScryptParams(), clock.System{})
	if _, err := ident.Login(ctx, "nobody@example.com", "wrong-password", "tnt_rollback"); err == nil {
		t.Fatal("unknown user login succeeded")
	}
}
