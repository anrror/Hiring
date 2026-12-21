//go:build pgtest

package outbox

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/events"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
)

func migrationFiles(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("../../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no migration files found")
	}
	return files
}

const (
	outboxAppDSN   = "postgres://ios_app:app_pw@127.0.0.1:55432/interviewos?sslmode=disable"
	outboxMigDSN   = "postgres://ios_migrator:mig_pw@127.0.0.1:55432/interviewos?sslmode=disable"
	outboxDispRole = "ios_outbox_dispatcher"
)

// TestPostgresOutboxAppendAndDrain verifies:
//   - Append writes a durable row inside the app's tenant transaction;
//   - the dispatcher role sees pending rows across tenants;
//   - Drain delivers and marks published exactly once;
//   - failed delivery increments attempts and stops the batch.
func TestPostgresOutboxAppendAndDrain(t *testing.T) {
	ctx := context.Background()
	if err := postgres.Migrate(ctx, outboxMigDSN, migrationFiles(t)...); err != nil {
		t.Fatal(err)
	}
	appDB, err := postgres.Open(ctx, outboxAppDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer appDB.Close()
	dispDB := openAsDispatcher(t, ctx)
	store := NewPostgresStore(appDB, dispDB)

	// Clean any leftovers from previous runs. Use the app connection inside a
	// tenant transaction: the dispatcher role has no DELETE privilege.
	for _, tenant := range []string{"tnt_outbox_a", "tnt_outbox_b"} {
		ensureTenant(t, ctx, tenant)
		if err := appDB.WithTenant(ctx, tenant, func(ctx context.Context, q postgres.Querier) error {
			_, err := q.Exec(ctx, "DELETE FROM outbox WHERE tenant_id=$1", tenant)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}

	delivered := map[string]int{}
	deliver := func(_ context.Context, env events.Envelope) error {
		delivered[env.Name]++
		if env.Name == "fail.me" {
			return errors.New("consumer down")
		}
		return nil
	}
	p := NewPublisher(store, deliver, false)

	before := time.Now().UTC()
	envs := []events.Envelope{
		{TenantID: "tnt_outbox_a", Name: "a.created", Payload: map[string]any{"id": "1"}, OccurredAt: before, Metadata: map[string]string{"actor_type": "api_key", "actor_id": "key_pg"}},
		{TenantID: "tnt_outbox_b", Name: "b.created", Payload: map[string]any{"id": "2"}, OccurredAt: before},
		{TenantID: "tnt_outbox_a", Name: "fail.me", Payload: map[string]any{"id": "3"}, OccurredAt: before},
	}
	for _, env := range envs {
		if err := p.Publish(ctx, env); err != nil {
			t.Fatalf("publish %s: %v", env.Name, err)
		}
	}
	pending, err := store.Pending(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, pe := range pending {
		names = append(names, pe.TenantID+"/"+pe.Name+"/"+pe.ID)
	}
	t.Logf("pending: %v", names)
	if len(pending) < 3 {
		t.Fatalf("pending = %d, want >= 3", len(pending))
	}
	// First drain delivers two and stops at the failing row.
	if err := p.Drain(ctx, 20); err == nil {
		t.Logf("drain returned nil; delivered=%v", delivered)
	} else {
		t.Logf("drain error: %v; delivered=%v", err, delivered)
	}
	if delivered["a.created"] != 1 || delivered["b.created"] != 1 {
		t.Fatalf("delivered = %v", delivered)
	}
	// The failing row must remain pending with attempts incremented.
	pending, _ = store.Pending(ctx, 20)
	var failed *Entry
	for i := range pending {
		if pending[i].Name == "fail.me" {
			failed = &pending[i]
		}
	}
	if failed == nil {
		t.Fatal("failed row was marked published instead of retained")
	}
	if failed.Attempts == 0 || failed.LastError == "" {
		t.Fatalf("failure not recorded: attempts=%d last=%q", failed.Attempts, failed.LastError)
	}
	// Make the consumer healthy and drain again: only the failed row delivers.
	deliver = func(_ context.Context, env events.Envelope) error {
		delivered[env.Name]++
		return nil
	}
	p = NewPublisher(store, deliver, false)
	if err := p.Drain(ctx, 20); err != nil {
		t.Fatalf("second drain: %v", err)
	}
	// fail.me was attempted once (failed) then retried once; the successful
	// rows must not be redelivered.
	if delivered["fail.me"] != 2 || delivered["a.created"] != 1 || delivered["b.created"] != 1 {
		t.Fatalf("unexpected deliveries after retry: %v", delivered)
	}
}

func openAsDispatcher(t *testing.T, ctx context.Context) *postgres.DB {
	t.Helper()
	// A dedicated dispatcher login is used locally; production would use a
	// workload identity with the same narrow grants.
	db, err := postgres.Open(ctx, "postgres://ios_outbox_dispatcher:disp_pw@127.0.0.1:55432/interviewos?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func ensureTenant(t *testing.T, ctx context.Context, tenant string) {
	t.Helper()
	mig, err := postgres.Open(ctx, outboxMigDSN)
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
