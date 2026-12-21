// Package outbox provides a transactional outbox for domain events.
//
// Application services publish through the events.Bus port. The outbox
// Publisher implements that port by appending an outbox row; a dispatcher then
// delivers rows to downstream consumers at least once. In production the append
// runs inside the same PostgreSQL transaction as the aggregate write and rows
// are drained by a worker; the in-memory store here mirrors that contract so
// application code does not change when the adapter is swapped.
package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/events"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
)

// Entry is one persisted outbox row. Payload is JSON so a database-backed store
// can round-trip it without knowing payload types.
type Entry struct {
	ID          string
	TenantID    string
	Name        string
	Payload     []byte
	OccurredAt  time.Time
	PublishedAt *time.Time
	Attempts    int
	LastError   string
	// DeadLettered marks a row that exceeded the retry budget. Dead letters are
	// kept for inspection and are never claimed again.
	DeadLettered bool
	// Metadata attributes the event to its actor (actor_type / actor_id). It is
	// persisted with the row so attribution survives the asynchronous hop.
	Metadata map[string]string
}

// Store is the persistence port for outbox rows.
type Store interface {
	Append(ctx context.Context, entry Entry) error
	Pending(ctx context.Context, limit int) ([]Entry, error)
	MarkPublished(ctx context.Context, id string) error
	MarkFailed(ctx context.Context, id, reason string) error
}

// Claimer is an optional Store extension for multi-worker dispatchers. Claim
// atomically leases up to limit rows that are ready for delivery and returns
// them; a leased row is not claimed again until its lease expires. Stores used
// by a single worker (MemoryStore) may omit it: Publisher then falls back to
// Pending.
type Claimer interface {
	Claim(ctx context.Context, workerID string, lease time.Duration, limit int) ([]Entry, error)
}

// DeadLetterer is an optional Store extension for rows that exceeded the retry
// budget. Operators inspect them; they are never delivered automatically.
type DeadLetterer interface {
	DeadLetters(ctx context.Context, limit int) ([]Entry, error)
	DeadLetter(ctx context.Context, id, reason string) error
}

// Requeuer is an optional Store extension used by operators to retry a
// dead-lettered row after the downstream consumer has been fixed. Requeue
// resets the attempt count and makes the row claimable again.
type Requeuer interface {
	RequeueDeadLetter(ctx context.Context, id string) error
}

// MemoryStore is an in-memory Store. Appends are serialized; ordering is by
// insertion. It is not durable and is for dev/tests only.
type MemoryStore struct {
	mu   sync.Mutex
	rows []Entry
}

func NewMemoryStore() *MemoryStore { return &MemoryStore{} }

func (s *MemoryStore) Append(_ context.Context, entry Entry) error {
	if entry.TenantID == "" || entry.Name == "" {
		return errors.New("outbox: tenant and event name are required")
	}
	if entry.ID == "" {
		entry.ID = idgen.New("out")
	}
	if entry.OccurredAt.IsZero() {
		entry.OccurredAt = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows = append(s.rows, entry)
	return nil
}

func (s *MemoryStore) Pending(_ context.Context, limit int) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Entry, 0, limit)
	for _, row := range s.rows {
		if row.PublishedAt == nil && !row.DeadLettered {
			out = append(out, row)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

// DeadLetter marks a row as permanently failed (in-memory equivalent of the
// PostgreSQL dead_lettered_at column). It is kept and no longer returned by
// Pending.
func (s *MemoryStore) DeadLetter(_ context.Context, id, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.rows {
		if s.rows[i].ID == id {
			s.rows[i].DeadLettered = true
			s.rows[i].Attempts++
			s.rows[i].LastError = reason
			return nil
		}
	}
	return fmt.Errorf("outbox: entry %s not found", id)
}

// DeadLetters returns rows that exceeded the retry budget, oldest first.
func (s *MemoryStore) DeadLetters(_ context.Context, limit int) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Entry, 0, limit)
	for _, row := range s.rows {
		if row.DeadLettered {
			out = append(out, row)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

// RequeueDeadLetter makes a dead-lettered row deliverable again with a fresh
// attempt budget (in-memory equivalent of clearing dead_lettered_at).
func (s *MemoryStore) RequeueDeadLetter(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.rows {
		if s.rows[i].ID != id {
			continue
		}
		if !s.rows[i].DeadLettered {
			return fmt.Errorf("outbox: entry %s is not dead-lettered", id)
		}
		s.rows[i].DeadLettered = false
		s.rows[i].Attempts = 0
		s.rows[i].LastError = ""
		return nil
	}
	return fmt.Errorf("outbox: entry %s not found", id)
}

func (s *MemoryStore) MarkPublished(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.rows {
		if s.rows[i].ID == id {
			now := time.Now().UTC()
			s.rows[i].PublishedAt = &now
			return nil
		}
	}
	return fmt.Errorf("outbox: entry %s not found", id)
}

func (s *MemoryStore) MarkFailed(_ context.Context, id, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.rows {
		if s.rows[i].ID == id {
			s.rows[i].Attempts++
			s.rows[i].LastError = reason
			return nil
		}
	}
	return fmt.Errorf("outbox: entry %s not found", id)
}

// Publisher implements events.Bus by appending to the outbox. It optionally
// drains immediately (AutoDrain) for the single-process dev build; production
// leaves AutoDrain off and runs a dispatcher loop so a consumer failure cannot
// roll back or fail the business transaction.
type Publisher struct {
	store     Store
	deliver   DeliveryFunc
	autoDrain bool
	mu        sync.Mutex

	// Optional multi-worker settings (zero values keep single-worker behavior).
	workerID    string
	lease       time.Duration
	maxAttempts int
}

// DeliveryFunc delivers one envelope to the in-process bus or broker.
type DeliveryFunc func(ctx context.Context, env events.Envelope) error

func NewPublisher(store Store, deliver DeliveryFunc, autoDrain bool) *Publisher {
	return &Publisher{store: store, deliver: deliver, autoDrain: autoDrain}
}

// WithWorker configures claim-based draining: each Drain claims rows with a
// lease under workerID (requires the store to implement Claimer) and moves
// rows that reach maxAttempts to the dead-letter set instead of retrying them
// forever. maxAttempts <= 0 means 10.
func (p *Publisher) WithWorker(workerID string, lease time.Duration, maxAttempts int) *Publisher {
	if lease <= 0 {
		lease = 30 * time.Second
	}
	if maxAttempts <= 0 {
		maxAttempts = 10
	}
	if workerID == "" {
		workerID = idgen.New("worker")
	}
	p.workerID, p.lease, p.maxAttempts = workerID, lease, maxAttempts
	return p
}

// Publish serializes the envelope payload into the outbox. It does not deliver
// unless AutoDrain is enabled; the dispatcher owns retry and idempotency.
func (p *Publisher) Publish(ctx context.Context, env events.Envelope) error {
	if env.TenantID == "" || env.Name == "" {
		return errors.New("outbox: tenant and event name are required")
	}
	payload, err := json.Marshal(env.Payload)
	if err != nil {
		return fmt.Errorf("outbox: marshal payload: %w", err)
	}
	id := env.ID
	if id == "" {
		id = idgen.New("out")
	}
	entry := Entry{
		ID: id, TenantID: env.TenantID, Name: env.Name, Payload: payload,
		OccurredAt: env.OccurredAt, Metadata: env.Metadata,
	}
	if err := p.store.Append(ctx, entry); err != nil {
		return err
	}
	if p.autoDrain && p.deliver != nil {
		// Best-effort drain. A failure is recorded on the row and retried by the
		// dispatcher; it must not fail the business operation in dev either.
		_ = p.Drain(ctx, 50)
	}
	return nil
}

// Subscribe is a no-op: subscribers register on the downstream bus, not the
// outbox publisher. It satisfies events.Bus for wiring convenience.
func (p *Publisher) Subscribe(string, events.Handler) {}

// Drain delivers pending rows in insertion order. Each row is delivered to all
// downstream handlers before it is marked published. A failing row stops the
// batch so ordering per tenant is preserved; it is retried next drain.
func (p *Publisher) Drain(ctx context.Context, limit int) error {
	if p.deliver == nil {
		return errors.New("outbox: no delivery function configured")
	}
	if limit <= 0 {
		limit = 100
	}
	// Serialize drains within this process. Across processes, a store that
	// implements Claimer (PostgreSQL) leases rows so worker pools never deliver
	// the same row twice; the in-memory store is single-process by definition.
	p.mu.Lock()
	defer p.mu.Unlock()
	rows, err := p.claim(ctx, limit)
	if err != nil {
		return err
	}
	for _, row := range rows {
		var payload any
		if len(row.Payload) > 0 {
			if err := json.Unmarshal(row.Payload, &payload); err != nil {
				_ = p.recordFailure(ctx, row, "invalid payload: "+err.Error())
				continue
			}
		}
		env := events.Envelope{
			ID: row.ID, TenantID: row.TenantID, Name: row.Name,
			OccurredAt: row.OccurredAt, Payload: payload, Metadata: row.Metadata,
		}
		if err := p.deliver(ctx, env); err != nil {
			_ = p.recordFailure(ctx, row, err.Error())
			return fmt.Errorf("outbox: deliver %s (%s): %w", row.ID, row.Name, err)
		}
		if err := p.store.MarkPublished(ctx, row.ID); err != nil {
			return err
		}
	}
	return nil
}

// claim returns the next batch. A Claimer store (PostgreSQL) is always claimed
// with a lease, even when WithWorker was not called: that keeps every
// dispatcher replica from double-delivering rows. The plain Pending read is
// only for stores without claim support (the in-memory dev store).
func (p *Publisher) claim(ctx context.Context, limit int) ([]Entry, error) {
	if claimer, ok := p.store.(Claimer); ok {
		workerID := p.workerID
		if workerID == "" {
			workerID = idgen.New("worker")
		}
		lease := p.lease
		if lease <= 0 {
			lease = 30 * time.Second
		}
		return claimer.Claim(ctx, workerID, lease, limit)
	}
	return p.store.Pending(ctx, limit)
}

// PendingCount reports the number of deliverable rows, when the store can
// answer cheaply. It is used as a queue-depth gauge by operators. Stores
// without the extension return -1 and no error.
func (p *Publisher) PendingCount(ctx context.Context) (int, error) {
	type counter interface {
		PendingCount(ctx context.Context) (int, error)
	}
	c, ok := p.store.(counter)
	if !ok {
		return -1, nil
	}
	return c.PendingCount(ctx)
}

// DeadLetters returns permanently failed rows for operator inspection when the
// store supports dead-lettering. It is never used by the delivery loop.
func (p *Publisher) DeadLetters(ctx context.Context, limit int) ([]Entry, error) {
	dl, ok := p.store.(DeadLetterer)
	if !ok {
		return nil, errors.New("outbox: store does not support dead letters")
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	return dl.DeadLetters(ctx, limit)
}

// Requeue retries a dead-lettered row after the consumer has been fixed.
func (p *Publisher) Requeue(ctx context.Context, id string) error {
	rq, ok := p.store.(Requeuer)
	if !ok {
		return errors.New("outbox: store does not support requeue")
	}
	if id == "" {
		return errors.New("outbox: entry id is required")
	}
	return rq.RequeueDeadLetter(ctx, id)
}

// recordFailure bumps the attempt count and, once maxAttempts is reached,
// dead-letters the row so it is retained for inspection instead of retried
// forever. Stores without dead-letter support keep the old retry behavior.
func (p *Publisher) recordFailure(ctx context.Context, row Entry, reason string) error {
	attempts := row.Attempts + 1
	if p.maxAttempts > 0 && attempts >= p.maxAttempts {
		if dl, ok := p.store.(DeadLetterer); ok {
			return dl.DeadLetter(ctx, row.ID, reason)
		}
	}
	return p.store.MarkFailed(ctx, row.ID, reason)
}

// Run drains periodically until ctx is cancelled. Errors are surfaced through
// onError when provided (metrics/log adapter), never panicking the process.
func (p *Publisher) Run(ctx context.Context, interval time.Duration, onError func(error)) {
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := p.Drain(ctx, 200); err != nil && onError != nil {
				onError(err)
			}
		}
	}
}
