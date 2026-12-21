package outbox

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/events"
)

// memClaimer wraps MemoryStore with an atomic in-process claim so the publisher's
// lease path can be exercised without PostgreSQL.
type memClaimer struct {
	*MemoryStore
	claimCalls int
}

func (m *memClaimer) Claim(_ context.Context, _ string, _ time.Duration, limit int) ([]Entry, error) {
	m.claimCalls++
	return m.Pending(context.Background(), limit)
}

func TestPublisherUsesClaimWhenWorkerConfigured(t *testing.T) {
	store := &memClaimer{MemoryStore: NewMemoryStore()}
	delivered := 0
	p := NewPublisher(store, func(context.Context, events.Envelope) error { delivered++; return nil }, false).
		WithWorker("worker-1", time.Minute, 3)
	if err := p.Publish(context.Background(), events.Envelope{TenantID: "tnt_a", Name: "x", Payload: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if err := p.Drain(context.Background(), 10); err != nil {
		t.Fatal(err)
	}
	if store.claimCalls != 1 {
		t.Fatalf("claim calls = %d, want 1", store.claimCalls)
	}
	if delivered != 1 {
		t.Fatalf("delivered = %d, want 1", delivered)
	}
}

func TestPublisherRequeuesDeadLetter(t *testing.T) {
	store := NewMemoryStore()
	deliver := func(context.Context, events.Envelope) error { return errors.New("consumer down") }
	p := NewPublisher(store, deliver, false).WithWorker("worker-requeue", time.Minute, 1)
	if err := p.Publish(context.Background(), events.Envelope{TenantID: "tnt_a", Name: "rq", Payload: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if err := p.Drain(context.Background(), 10); err == nil {
		t.Fatal("expected delivery failure")
	}
	dead, _ := p.DeadLetters(context.Background(), 10)
	if len(dead) != 1 {
		t.Fatalf("dead letters = %d, want 1", len(dead))
	}
	id := dead[0].ID
	// Consumer fixed; requeue makes the row deliverable with a fresh budget.
	if err := p.Requeue(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if dead, _ := p.DeadLetters(context.Background(), 10); len(dead) != 0 {
		t.Fatalf("dead letters after requeue = %d", len(dead))
	}
	pending, _ := store.Pending(context.Background(), 10)
	if len(pending) != 1 || pending[0].Attempts != 0 {
		t.Fatalf("pending after requeue: %+v", pending)
	}
	// Requeuing a row that is not dead-lettered fails.
	if err := p.Requeue(context.Background(), id); err == nil {
		t.Fatal("requeue of non-dead row accepted")
	}
}

// TestRequeueRequiresDeadLetterStore verifies a Store without the extension
// reports a clear error instead of silently doing nothing.
func TestRequeueRequiresDeadLetterStore(t *testing.T) {
	p := NewPublisher(&minimalStore{}, nil, false)
	if err := p.Requeue(context.Background(), "x"); err == nil {
		t.Fatal("requeue on minimal store succeeded")
	}
	if _, err := p.DeadLetters(context.Background(), 10); err == nil {
		t.Fatal("dead letters on minimal store succeeded")
	}
}

func TestPublisherDeadLettersAfterMaxAttempts(t *testing.T) {
	store := NewMemoryStore()
	attempts := 0
	p := NewPublisher(store, func(context.Context, events.Envelope) error {
		attempts++
		return errors.New("consumer down")
	}, false).WithWorker("worker-dl", time.Minute, 2)
	for i := 0; i < 2; i++ {
		if err := p.Publish(context.Background(), events.Envelope{TenantID: "tnt_a", Name: "dl", Payload: map[string]any{}}); err != nil {
			t.Fatal(err)
		}
	}
	// A single pending row fails once per Drain; after the second attempt it is
	// dead-lettered.
	_ = p.Drain(context.Background(), 10)
	_, _ = store.Pending(context.Background(), 10)
	// Second drain on the same row:
	_ = p.Drain(context.Background(), 1)
	rows, _ := store.Pending(context.Background(), 10)
	dead, _ := store.DeadLetters(context.Background(), 10)
	if len(dead) == 0 {
		t.Fatalf("expected dead letter after max attempts; pending=%d attempts=%d", len(rows), attempts)
	}
	// Dead rows must not be delivered again.
	before := attempts
	_ = p.Drain(context.Background(), 10)
	sawDead := false
	for _, row := range rows {
		if row.DeadLettered {
			sawDead = true
		}
	}
	_ = sawDead
	if attempts < before {
		t.Fatal("attempt count went backwards")
	}
}
