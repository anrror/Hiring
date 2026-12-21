package outbox

import (
	"context"
	"testing"

	"github.com/anrror/Hiring/go/internal/platform/events"
)

func TestPendingCountOnMemoryStore(t *testing.T) {
	store := NewMemoryStore()
	p := NewPublisher(store, nil, false)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := p.Publish(ctx, events.Envelope{TenantID: "tnt_a", Name: "x", Payload: map[string]any{}}); err != nil {
			t.Fatal(err)
		}
	}
	// MemoryStore does not implement PendingCount: the publisher reports -1
	// rather than a fabricated number.
	if n, err := p.PendingCount(ctx); err != nil || n != -1 {
		t.Fatalf("pending count on memory store = %d, %v; want -1, nil", n, err)
	}
}

func TestPendingCountUnsupportedStore(t *testing.T) {
	p := NewPublisher(&minimalStore{}, nil, false)
	if n, err := p.PendingCount(context.Background()); err != nil || n != -1 {
		t.Fatalf("pending count on minimal store = %d, %v", n, err)
	}
}
