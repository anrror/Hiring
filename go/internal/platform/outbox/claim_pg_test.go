//go:build pgtest

package outbox

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/events"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
)

// TestPostgresOutboxConcurrentClaimDeliversOnce verifies the multi-worker
// dispatcher: several workers drain the same tenant's outbox concurrently; each
// row is claimed and delivered exactly once (SKIP LOCKED + lease).
func TestPostgresOutboxConcurrentClaimDeliversOnce(t *testing.T) {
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

	ensureTenant(t, ctx, "tnt_claim")
	if err := appDB.WithTenant(ctx, "tnt_claim", func(ctx context.Context, q postgres.Querier) error {
		_, err := q.Exec(ctx, "DELETE FROM outbox WHERE tenant_id='tnt_claim'")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	store := NewPostgresStore(appDB, dispDB)

	// Publish 20 events through the app connection.
	seed := NewPublisher(store, nil, false)
	for i := 0; i < 20; i++ {
		if err := seed.Publish(ctx, events.Envelope{
			TenantID: "tnt_claim", Name: "claim.test", Payload: map[string]any{"i": i},
			Metadata: map[string]string{"actor_type": "user", "actor_id": "u1"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	var (
		mu        sync.Mutex
		delivered = map[string]int{}
		wg        sync.WaitGroup
	)
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			p := NewPublisher(store, func(_ context.Context, env events.Envelope) error {
				// The dispatcher may claim other tenants' pending rows too;
				// only this test's tenant and event name are asserted.
				if env.TenantID == "tnt_claim" && env.Name == "claim.test" {
					mu.Lock()
					delivered[env.ID]++
					mu.Unlock()
				}
				return nil
			}, false).WithWorker("worker-"+string(rune('a'+n)), 30*time.Second, 5)
			// Each worker drains until empty; contention is handled by SKIP LOCKED.
			for i := 0; i < 10; i++ {
				if err := p.Drain(ctx, 5); err != nil {
					return
				}
			}
		}(w)
	}
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(delivered) != 20 {
		t.Fatalf("delivered %d distinct rows, want 20", len(delivered))
	}
	for id, count := range delivered {
		if count != 1 {
			t.Fatalf("row %s delivered %d times, want once", id, count)
		}
	}
	// No pending rows remain, and no claims are left leased.
	if err := appDB.WithTenant(ctx, "tnt_claim", func(ctx context.Context, q postgres.Querier) error {
		var pending int
		if err := q.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE tenant_id='tnt_claim' AND published_at IS NULL AND dead_lettered_at IS NULL").Scan(&pending); err != nil {
			return err
		}
		if pending != 0 {
			t.Fatalf("pending after concurrent drain = %d", pending)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestPostgresOutboxDeadLetterAfterMaxAttempts verifies retry exhaustion moves
// a row to dead letters and the dispatcher stops delivering it.
func TestPostgresOutboxDeadLetterAfterMaxAttempts(t *testing.T) {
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

	ensureTenant(t, ctx, "tnt_dlq")
	if err := appDB.WithTenant(ctx, "tnt_dlq", func(ctx context.Context, q postgres.Querier) error {
		_, err := q.Exec(ctx, "DELETE FROM outbox WHERE tenant_id='tnt_dlq'")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	store := NewPostgresStore(appDB, dispDB)
	seed := NewPublisher(store, nil, false)
	if err := seed.Publish(ctx, events.Envelope{TenantID: "tnt_dlq", Name: "always.fail", Payload: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	attempts := 0
	p := NewPublisher(store, func(context.Context, events.Envelope) error {
		attempts++
		return errors.New("consumer permanently down")
	}, false).WithWorker("dl-worker", time.Minute, 3)
	for i := 0; i < 4; i++ {
		_ = p.Drain(ctx, 10)
	}
	if attempts == 0 {
		t.Fatal("row was never attempted")
	}
	dead, err := store.DeadLetters(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range dead {
		if row.TenantID == "tnt_dlq" {
			found = true
		}
	}
	if !found {
		t.Fatalf("row not dead-lettered after max attempts; attempts=%d", attempts)
	}
	before := attempts
	// Dead rows must not be delivered again.
	_ = p.Drain(ctx, 10)
	if attempts != before {
		t.Fatalf("dead row redelivered: attempts %d -> %d", before, attempts)
	}
	// An operator can requeue the dead letter after fixing the consumer; it must
	// then be claimed again with a fresh attempt budget.
	var deadID string
	for _, row := range dead {
		if row.TenantID == "tnt_dlq" {
			deadID = row.ID
		}
	}
	if err := p.Requeue(ctx, deadID); err != nil {
		t.Fatalf("requeue: %v", err)
	}
	if rows, _ := store.DeadLetters(ctx, 100); containsTenant(rows, "tnt_dlq") {
		t.Fatal("requeued row still dead-lettered")
	}
	before = attempts
	_ = p.Drain(ctx, 10)
	if attempts <= before {
		t.Fatal("requeued row was not retried")
	}
}

func containsTenant(rows []Entry, tenant string) bool {
	for _, row := range rows {
		if row.TenantID == tenant {
			return true
		}
	}
	return false
}

// TestPostgresOutboxPendingCount verifies the queue-depth count used by the
// metrics collector excludes published and dead-lettered rows.
func TestPostgresOutboxPendingCount(t *testing.T) {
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
	const tenant = "tnt_pending_count"
	ensureTenant(t, ctx, tenant)
	if err := appDB.WithTenant(ctx, tenant, func(ctx context.Context, q postgres.Querier) error {
		_, err := q.Exec(ctx, "DELETE FROM outbox WHERE tenant_id=$1", tenant)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	store := NewPostgresStore(appDB, dispDB)
	p := NewPublisher(store, func(context.Context, events.Envelope) error { return nil }, false)
	for i := 0; i < 4; i++ {
		if err := p.Publish(ctx, events.Envelope{TenantID: tenant, Name: "count.test", Payload: map[string]any{}}); err != nil {
			t.Fatal(err)
		}
	}
	before, err := p.PendingCount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Drain(ctx, 2); err != nil {
		t.Fatal(err)
	}
	after, err := p.PendingCount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if before-after != 2 {
		t.Fatalf("pending count %d -> %d, want a decrease of 2", before, after)
	}
}
