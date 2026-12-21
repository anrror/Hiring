// Package events is the in-process event bus used by the modular monolith
// build. In production this is replaced by a transactional outbox + Kafka; the
// contract (envelope with tenant, ordered delivery, idempotent handlers) is the
// same, so application code does not change.
package events

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"
)

// Envelope is the only shape that crosses bounded-context boundaries.
type Envelope struct {
	ID         string
	TenantID   string
	Name       string
	OccurredAt time.Time
	Payload    any
	Metadata   map[string]string
}

// Envelope metadata keys. They carry attribution across the async boundary so
// the audit consumer can record who caused an action even though the HTTP
// principal is no longer available when the outbox row is later drained.
const (
	MetaActorType = "actor_type" // "user" | "api_key" | "system" | ...
	MetaActorID   = "actor_id"
)

// MachineActorID is the synthetic actor id used for API-key principals.
func MachineActorID(keyID string) string { return "apikey_" + keyID }

// Handler processes one event. Returning an error fails Publish so the caller
// can retry (or, in production, the outbox row stays unprocessed).
type Handler func(ctx context.Context, env Envelope) error

// Bus is the event transport.
type Bus interface {
	Publish(ctx context.Context, env Envelope) error
	Subscribe(name string, handler Handler)
}

// MemoryBus is a synchronous, ordered, in-process implementation. Handlers run
// in subscription order; a handler error aborts Publish. It is not durable and
// must not be used for cross-Cell communication.
type MemoryBus struct {
	mu       sync.RWMutex
	handlers map[string][]Handler
}

func NewMemoryBus() *MemoryBus {
	return &MemoryBus{handlers: make(map[string][]Handler)}
}

func (b *MemoryBus) Subscribe(name string, handler Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handlers[name] = append(b.handlers[name], handler)
}

func (b *MemoryBus) Publish(ctx context.Context, env Envelope) error {
	if env.TenantID == "" {
		return fmt.Errorf("events: tenant id is required")
	}
	if env.ID == "" {
		env.ID = newID()
	}
	if env.OccurredAt.IsZero() {
		env.OccurredAt = time.Now().UTC()
	}
	b.mu.RLock()
	handlers := append([]Handler(nil), b.handlers[env.Name]...)
	// "*" is an in-process dev convenience for cross-cutting consumers such as
	// audit. Production outbox consumers subscribe per topic; do not rely on the
	// wildcard across cells.
	handlers = append(handlers, b.handlers["*"]...)
	b.mu.RUnlock()
	for _, h := range handlers {
		if err := h(ctx, env); err != nil {
			return fmt.Errorf("events: handler for %s: %w", env.Name, err)
		}
	}
	return nil
}

func newID() string {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		panic("events: entropy unavailable: " + err.Error())
	}
	return "evt_" + hex.EncodeToString(buf[:])
}

// NeedTenant validates and returns the tenant on an envelope. Handlers should
// call this before touching tenant data.
func NeedTenant(env Envelope) (string, error) {
	if env.TenantID == "" {
		return "", fmt.Errorf("events: envelope missing tenant")
	}
	return env.TenantID, nil
}
