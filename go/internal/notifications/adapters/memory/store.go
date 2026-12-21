// Package memory implements the Notifications repository in process memory.
package memory

import (
	"context"
	"sort"
	"strings"
	"sync"

	domain "github.com/anrror/Hiring/go/internal/notifications/domain"
)

// Store is the in-memory notification repository. It mirrors the PostgreSQL
// contract: another tenant's notification is not found, saves enforce the
// optimistic version, and lists are newest first.
type Store struct {
	mu   sync.RWMutex
	rows map[string]map[string]*domain.Notification
}

func NewStore() *Store {
	return &Store{rows: map[string]map[string]*domain.Notification{}}
}

func clone(n *domain.Notification) *domain.Notification {
	return domain.Rehydrate(n.ID(), n.TenantID(), n.Channel(), n.Template(), n.ToEmail(), n.Subject(), n.Body(),
		n.Link(), n.Status(), n.RefType(), n.RefID(), n.CreatedBy(), n.Version(), n.CreatedAt(), n.SentAt())
}

func (s *Store) Save(_ context.Context, tenantID string, n *domain.Notification) error {
	if strings.TrimSpace(tenantID) == "" || n == nil || n.TenantID() != tenantID {
		return domain.ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rows[tenantID] == nil {
		s.rows[tenantID] = map[string]*domain.Notification{}
	}
	cur := s.rows[tenantID][n.ID()]
	if cur != nil {
		if cur.Version() != n.BaseVersion() {
			return domain.ErrVersionConflict
		}
	} else if n.BaseVersion() > 1 {
		return domain.ErrVersionConflict
	}
	s.rows[tenantID][n.ID()] = clone(n)
	return nil
}

func (s *Store) FindByID(_ context.Context, tenantID, id string) (*domain.Notification, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if n := s.rows[tenantID][id]; n != nil {
		return clone(n), nil
	}
	return nil, domain.ErrNotFound
}

func (s *Store) List(_ context.Context, tenantID string, limit int) ([]*domain.Notification, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*domain.Notification, 0, len(s.rows[tenantID]))
	for _, n := range s.rows[tenantID] {
		out = append(out, clone(n))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt().Equal(out[j].CreatedAt()) {
			return out[i].ID() > out[j].ID()
		}
		return out[i].CreatedAt().After(out[j].CreatedAt())
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
