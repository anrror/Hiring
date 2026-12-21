package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/events"
)

type downBus struct {
	mu       sync.Mutex
	handlers map[string][]events.Handler
}

func newDownBus() *downBus { return &downBus{handlers: map[string][]events.Handler{}} }

func (b *downBus) Subscribe(name string, h events.Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handlers[name] = append(b.handlers[name], h)
}

func (b *downBus) Publish(ctx context.Context, env events.Envelope) error {
	b.mu.Lock()
	handlers := append([]events.Handler(nil), b.handlers[env.Name]...)
	b.mu.Unlock()
	for _, h := range handlers {
		if err := h(ctx, env); err != nil {
			return err
		}
	}
	return nil
}

func TestPublishPersistsAndDrainDelivers(t *testing.T) {
	store := NewMemoryStore()
	bus := newDownBus()
	seen := 0
	bus.Subscribe("interview.session_created", func(_ context.Context, env events.Envelope) error {
		seen++
		m, ok := env.Payload.(map[string]any)
		if !ok {
			t.Fatalf("payload type = %T, want map", env.Payload)
		}
		if m["session_id"] != "s1" {
			t.Fatalf("session_id = %v", m["session_id"])
		}
		return nil
	})
	p := NewPublisher(store, bus.Publish, false)
	err := p.Publish(context.Background(), events.Envelope{
		TenantID: "tnt_a", Name: "interview.session_created",
		Payload: map[string]any{"session_id": "s1"}, OccurredAt: time.Unix(1000, 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen != 0 {
		t.Fatal("publish must not deliver when autoDrain is off")
	}
	pending, _ := store.Pending(context.Background(), 10)
	if len(pending) != 1 {
		t.Fatalf("pending = %d, want 1", len(pending))
	}
	// Payload must be JSON, not raw Go value.
	if !strings.Contains(string(pending[0].Payload), "s1") {
		t.Fatalf("payload = %s", pending[0].Payload)
	}
	var decoded map[string]any
	if err := json.Unmarshal(pending[0].Payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if err := p.Drain(context.Background(), 10); err != nil {
		t.Fatal(err)
	}
	if seen != 1 {
		t.Fatalf("seen = %d, want 1", seen)
	}
	pending, _ = store.Pending(context.Background(), 10)
	if len(pending) != 0 {
		t.Fatalf("pending after drain = %d, want 0", len(pending))
	}
	// Draining again must not redeliver.
	if err := p.Drain(context.Background(), 10); err != nil {
		t.Fatal(err)
	}
	if seen != 1 {
		t.Fatalf("redelivered: seen = %d", seen)
	}
}

func TestFailedDeliveryRecordsAttemptAndRetries(t *testing.T) {
	store := NewMemoryStore()
	bus := newDownBus()
	fail := true
	delivered := 0
	bus.Subscribe("x", func(_ context.Context, _ events.Envelope) error {
		if fail {
			return errors.New("downstream unavailable")
		}
		delivered++
		return nil
	})
	p := NewPublisher(store, bus.Publish, false)
	if err := p.Publish(context.Background(), events.Envelope{TenantID: "tnt_a", Name: "x", Payload: map[string]any{"k": 1}}); err != nil {
		t.Fatal(err)
	}
	if err := p.Drain(context.Background(), 10); err == nil {
		t.Fatal("expected drain to surface delivery failure")
	}
	pending, _ := store.Pending(context.Background(), 10)
	if len(pending) != 1 || pending[0].Attempts != 1 || pending[0].LastError == "" {
		t.Fatalf("failure was not recorded: %+v", pending)
	}
	fail = false
	if err := p.Drain(context.Background(), 10); err != nil {
		t.Fatal(err)
	}
	if delivered != 1 {
		t.Fatalf("delivered = %d, want 1", delivered)
	}
	pending, _ = store.Pending(context.Background(), 10)
	if len(pending) != 0 {
		t.Fatalf("still pending: %+v", pending)
	}
}

// TestPublisherPreservesEnvelopeMetadata verifies that actor attribution
// survives the in-memory outbox hop (the same contract the PG store has).
func TestPublisherPreservesEnvelopeMetadata(t *testing.T) {
	store := NewMemoryStore()
	var got events.Envelope
	p := NewPublisher(store, func(_ context.Context, env events.Envelope) error {
		got = env
		return nil
	}, false)
	if err := p.Publish(context.Background(), events.Envelope{
		TenantID: "tnt_a", Name: "meta.test", Payload: map[string]any{"k": 1},
		Metadata: map[string]string{"actor_type": "api_key", "actor_id": "key_1"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := p.Drain(context.Background(), 10); err != nil {
		t.Fatal(err)
	}
	if got.Metadata["actor_type"] != "api_key" || got.Metadata["actor_id"] != "key_1" {
		t.Fatalf("metadata lost: %+v", got.Metadata)
	}
}

func TestPublishValidation(t *testing.T) {
	p := NewPublisher(NewMemoryStore(), nil, false)
	if err := p.Publish(context.Background(), events.Envelope{Name: "x"}); err == nil {
		t.Fatal("missing tenant must fail")
	}
	if err := p.Publish(context.Background(), events.Envelope{TenantID: "tnt_a"}); err == nil {
		t.Fatal("missing event name must fail")
	}
}

func TestAutoDrainDeliversImmediately(t *testing.T) {
	store := NewMemoryStore()
	bus := newDownBus()
	seen := 0
	bus.Subscribe("x", func(_ context.Context, _ events.Envelope) error { seen++; return nil })
	p := NewPublisher(store, bus.Publish, true)
	if err := p.Publish(context.Background(), events.Envelope{TenantID: "tnt_a", Name: "x", Payload: nil}); err != nil {
		t.Fatal(err)
	}
	if seen != 1 {
		t.Fatalf("seen = %d, want 1", seen)
	}
}
