// Package memory is an in-memory adapter for the Agent run port.
package memory

import (
	"context"
	"sync"

	domain "github.com/anrror/Hiring/go/internal/agent/domain"
)

type RunRepo struct {
	mu   sync.RWMutex
	rows map[string]map[string]*domain.AgentRun
}

func NewRunRepo() *RunRepo { return &RunRepo{rows: map[string]map[string]*domain.AgentRun{}} }

func (r *RunRepo) Save(_ context.Context, tenantID string, run *domain.AgentRun) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rows[tenantID] == nil {
		r.rows[tenantID] = map[string]*domain.AgentRun{}
	}
	if cur := r.rows[tenantID][run.ID()]; cur != nil && cur.Version() > run.Version() {
		return domain.ErrVersionConflict
	}
	r.rows[tenantID][run.ID()] = run
	return nil
}

func (r *RunRepo) FindByID(_ context.Context, tenantID, id string) (*domain.AgentRun, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if run := r.rows[tenantID][id]; run != nil {
		return run, nil
	}
	return nil, domain.ErrNotFound
}

func (r *RunRepo) List(_ context.Context, tenantID string, limit int) ([]*domain.AgentRun, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*domain.AgentRun, 0, limit)
	for _, run := range r.rows[tenantID] {
		out = append(out, run)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}
