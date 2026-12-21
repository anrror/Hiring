// Package memory is an in-memory adapter for the Evidence domain ports. Tenant
// scoping mirrors RLS semantics.
package memory

import (
	"context"
	"sync"

	domain "github.com/anrror/Hiring/go/internal/evidence/domain"
)

type EvalRepo struct {
	mu     sync.RWMutex
	byID   map[string]map[string]*domain.Evaluation
	bySess map[string]map[string]string
}

func NewEvalRepo() *EvalRepo {
	return &EvalRepo{byID: map[string]map[string]*domain.Evaluation{}, bySess: map[string]map[string]string{}}
}

func (r *EvalRepo) Save(_ context.Context, tenantID string, e *domain.Evaluation) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byID[tenantID] == nil {
		r.byID[tenantID] = map[string]*domain.Evaluation{}
	}
	if cur := r.byID[tenantID][e.ID()]; cur != nil && cur.Version() > e.Version() {
		return domain.ErrVersionConflict
	}
	// A session has one live scorecard. Saving a different aggregate for a
	// session that already has one is the same conflict as the PostgreSQL
	// unique index.
	if existingID := r.bySess[tenantID][e.SessionID()]; existingID != "" && existingID != e.ID() {
		return domain.ErrEvaluationExists
	}
	r.byID[tenantID][e.ID()] = e
	if r.bySess[tenantID] == nil {
		r.bySess[tenantID] = map[string]string{}
	}
	r.bySess[tenantID][e.SessionID()] = e.ID()
	return nil
}

func (r *EvalRepo) FindByID(_ context.Context, tenantID, id string) (*domain.Evaluation, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if e := r.byID[tenantID][id]; e != nil {
		return e, nil
	}
	return nil, domain.ErrNotFound
}

// DeleteBySession removes all scorecards for a session and its session index.
func (r *EvalRepo) DeleteBySession(_ context.Context, tenantID, sessionID string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := r.bySess[tenantID][sessionID]
	if id == "" {
		return 0, nil
	}
	delete(r.byID[tenantID], id)
	delete(r.bySess[tenantID], sessionID)
	return 1, nil
}

func (r *EvalRepo) FindBySession(_ context.Context, tenantID, sessionID string) (*domain.Evaluation, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	id := r.bySess[tenantID][sessionID]
	if id == "" {
		return nil, domain.ErrNotFound
	}
	if e := r.byID[tenantID][id]; e != nil {
		return e, nil
	}
	return nil, domain.ErrNotFound
}
