// Package application holds audit use cases: append-only recording, tenant-
// scoped listing and chain verification. The audit log is a cross-context
// consumer of domain events; other contexts never write it directly.
package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	domain "github.com/anrror/Hiring/go/internal/audit/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
)

// Repository is the audit port. It has no update/delete methods.
type Repository interface {
	Append(ctx context.Context, tenantID string, entry domain.Entry) error
	List(ctx context.Context, tenantID string, limit int) ([]domain.Entry, error)
	LastHash(ctx context.Context, tenantID string) (string, error)
}

// ChainTx is an optional port. A durable repository implements it by opening a
// tenant transaction that holds a per-tenant lock for the duration of fn, so
// LastHash+Append are serialized across replicas. The service's in-process
// mutex only protects one process.
type ChainTx interface {
	WithChain(ctx context.Context, tenantID string, fn func(ctx context.Context) error) error
}

// Service records and queries audit entries. Appends are serialized per tenant
// inside this process; the production adapter relies on a row lock/sequence in
// PostgreSQL to achieve the same chain guarantee across replicas.
type Service struct {
	mu    sync.Mutex
	repo  Repository
	clock clock.Clock
}

func NewService(repo Repository, clk clock.Clock) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	return &Service{repo: repo, clock: clk}
}

// Record appends an audit entry, computing the hash chain. It is used by
// application services (and by the event subscriber adapter).
func (s *Service) Record(ctx context.Context, tenantID string, actorType domain.ActorType, actorID, action, entityType, entityID string, metadata map[string]any) error {
	if tenantID == "" || action == "" {
		return apperr.Invalid("tenant and action are required")
	}
	entry, err := domain.NewEntry(tenantID, actorType, actorID, action, entityType, entityID, metadata, s.clock.Now())
	if err != nil {
		return apperr.Invalid(err.Error())
	}
	entry.ID = idgen.New("aud")
	if tx, ok := s.repo.(ChainTx); ok {
		return tx.WithChain(ctx, tenantID, func(txCtx context.Context) error {
			return s.appendWithLock(txCtx, tenantID, entry)
		})
	}
	return s.appendWithLock(ctx, tenantID, entry)
}

func (s *Service) appendWithLock(ctx context.Context, tenantID string, entry *domain.Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, err := s.repo.LastHash(ctx, tenantID)
	if err != nil {
		return apperr.Internal(err)
	}
	entry.PrevHash = prev
	entry.Hash = hashEntry(*entry, prev)
	if err := s.repo.Append(ctx, tenantID, *entry); err != nil {
		return apperr.Internal(err)
	}
	return nil
}

// List returns tenant-scoped entries newest first, verifying the chain.
func (s *Service) List(ctx context.Context, limit int) ([]domain.Entry, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleAuditor)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	entries, err := s.repo.List(ctx, string(tid), limit)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	if err := domain.VerifyChain(entries); err != nil {
		return nil, apperr.Internal(err)
	}
	return entries, nil
}

func hashEntry(e domain.Entry, prev string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s|%s|%s|%s|%s|%s|%s|%s|%s", e.ID, e.TenantID, e.ActorType, e.ActorID, e.Action,
		e.EntityType, e.EntityID, e.OccurredAt.UTC().Format(time.RFC3339Nano), prev)
	return hex.EncodeToString(h.Sum(nil))
}

// MemoryRepo is an in-memory append-only repository. It enforces no update or
// delete by simply not offering those methods.
type MemoryRepo struct {
	mu   sync.RWMutex
	rows map[string][]domain.Entry
}

func NewMemoryRepo() *MemoryRepo { return &MemoryRepo{rows: map[string][]domain.Entry{}} }

func (r *MemoryRepo) Append(_ context.Context, tenantID string, entry domain.Entry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows[tenantID] = append(r.rows[tenantID], entry)
	return nil
}

func (r *MemoryRepo) List(_ context.Context, tenantID string, limit int) ([]domain.Entry, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rows := r.rows[tenantID]
	if len(rows) > limit {
		rows = rows[len(rows)-limit:]
	}
	out := make([]domain.Entry, len(rows))
	copy(out, rows)
	return out, nil
}

func (r *MemoryRepo) LastHash(_ context.Context, tenantID string) (string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rows := r.rows[tenantID]
	if len(rows) == 0 {
		return "", nil
	}
	return rows[len(rows)-1].Hash, nil
}

var _ = errors.Is
