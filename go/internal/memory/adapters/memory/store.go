// Package memory implements the Hiring Memory repository in process memory.
package memory

import (
	"context"
	"sort"
	"strings"
	"sync"

	domain "github.com/anrror/Hiring/go/internal/memory/domain"
)

// Store is the in-memory memory Repository. It mirrors the PostgreSQL
// contract: another tenant's entry is reported as not found, the stored value
// is a copy, saves enforce optimistic locking, and edits to an inactive entry
// should not revive it implicitly (the caller passes the desired state).
type Store struct {
	mu   sync.RWMutex
	rows map[string]map[string]*domain.Memory // tenant -> id -> entry
}

func NewStore() *Store {
	return &Store{rows: make(map[string]map[string]*domain.Memory)}
}

func clone(m *domain.Memory) *domain.Memory {
	return domain.Rehydrate(m.ID(), m.TenantID(), m.Kind(), m.Title(), m.Content(), m.SourceType(), m.SourceID(),
		m.Active(), m.CreatedBy(), m.Version(), m.CreatedAt(), m.UpdatedAt())
}

func (s *Store) Save(_ context.Context, tenantID string, m *domain.Memory) error {
	if strings.TrimSpace(tenantID) == "" || m == nil || m.TenantID() != tenantID {
		return domain.ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rows[tenantID] == nil {
		s.rows[tenantID] = map[string]*domain.Memory{}
	}
	cur := s.rows[tenantID][m.ID()]
	if cur != nil {
		if cur.Version() != m.BaseVersion() {
			return domain.ErrVersionConflict
		}
	} else if m.BaseVersion() > 1 {
		return domain.ErrVersionConflict
	}
	s.rows[tenantID][m.ID()] = clone(m)
	return nil
}

func (s *Store) FindByID(_ context.Context, tenantID, id string) (*domain.Memory, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if m := s.rows[tenantID][id]; m != nil {
		return clone(m), nil
	}
	return nil, domain.ErrNotFound
}

// List returns every entry of the tenant, newest first, bounded by limit.
func (s *Store) List(_ context.Context, tenantID string, limit int) ([]*domain.Memory, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*domain.Memory, 0, len(s.rows[tenantID]))
	for _, m := range s.rows[tenantID] {
		out = append(out, clone(m))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt().Equal(out[j].CreatedAt()) {
			return out[i].ID() < out[j].ID()
		}
		return out[i].CreatedAt().After(out[j].CreatedAt())
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ListActive returns active entries, oldest first (stable prompt ordering),
// bounded by limit. Inactive entries are excluded so prompt context cannot
// include retired guidance.
func (s *Store) ListActive(_ context.Context, tenantID string, limit int) ([]*domain.Memory, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*domain.Memory, 0, len(s.rows[tenantID]))
	for _, m := range s.rows[tenantID] {
		if m.Active() {
			out = append(out, clone(m))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt().Equal(out[j].CreatedAt()) {
			return out[i].ID() < out[j].ID()
		}
		return out[i].CreatedAt().Before(out[j].CreatedAt())
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
