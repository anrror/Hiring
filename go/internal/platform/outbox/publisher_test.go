package outbox

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/events"
)

type failingStore struct {
	MemoryStore
	failPending bool
	failAppend  bool
	failMark    bool
}

func (s *failingStore) Append(ctx context.Context, e Entry) error {
	if s.failAppend {
		return errors.New("db unavailable")
	}
	return s.MemoryStore.Append(ctx, e)
}
func (s *failingStore) Pending(ctx context.Context, limit int) ([]Entry, error) {
	if s.failPending {
		return nil, errors.New("db unavailable")
	}
	return s.MemoryStore.Pending(ctx, limit)
}
func (s *failingStore) MarkPublished(ctx context.Context, id string) error {
	if s.failMark {
		return errors.New("db unavailable")
	}
	return s.MemoryStore.MarkPublished(ctx, id)
}

func TestDrainErrorsSurface(t *testing.T) {
	store := &failingStore{failPending: true}
	p := NewPublisher(store, func(context.Context, events.Envelope) error { return nil }, false)
	if err := p.Drain(context.Background(), 5); err == nil {
		t.Fatal("expected pending error to surface")
	}
}

func TestPublishStoreErrorPropagates(t *testing.T) {
	store := &failingStore{failAppend: true}
	p := NewPublisher(store, nil, false)
	if err := p.Publish(context.Background(), events.Envelope{TenantID: "t", Name: "x"}); err == nil {
		t.Fatal("expected append error")
	}
}

func TestDrainStopsOnDeliveryFailurePreservesOrder(t *testing.T) {
	store := NewMemoryStore()
	seen := []string{}
	deliver := func(_ context.Context, env events.Envelope) error {
		seen = append(seen, env.ID)
		if env.Name == "b" {
			return errors.New("boom")
		}
		return nil
	}
	p := NewPublisher(store, deliver, false)
	for _, name := range []string{"a", "b", "c"} {
		_ = p.Publish(context.Background(), events.Envelope{TenantID: "t", Name: name, OccurredAt: time.Unix(1, 0)})
	}
	if err := p.Drain(context.Background(), 10); err == nil {
		t.Fatal("expected failure")
	}
	if len(seen) != 2 {
		t.Fatalf("seen = %v, want a then b only", seen)
	}
	pending, _ := store.Pending(context.Background(), 10)
	if len(pending) != 2 {
		t.Fatalf("pending = %d, want b and c", len(pending))
	}
	if pending[0].Name != "b" || pending[1].Name != "c" {
		t.Fatalf("unexpected pending order: %+v", pending)
	}
}

func TestDrainInvalidPayloadRecorded(t *testing.T) {
	store := NewMemoryStore()
	_ = store.Append(context.Background(), Entry{TenantID: "t", Name: "x", Payload: []byte("{not json")})
	delivered := 0
	p := NewPublisher(store, func(context.Context, events.Envelope) error { delivered++; return nil }, false)
	if err := p.Drain(context.Background(), 10); err != nil {
		t.Fatal(err)
	}
	if delivered != 0 {
		t.Fatal("invalid payload must not be delivered")
	}
	rows, _ := store.Pending(context.Background(), 10)
	if len(rows) != 1 || rows[0].Attempts != 1 || rows[0].LastError == "" {
		t.Fatalf("invalid payload not recorded: %+v", rows)
	}
}
