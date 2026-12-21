// Package memory is an in-memory adapter for the interview domain ports.
// It exists for local development and tests. It mirrors PostgreSQL RLS
// semantics by treating a record from another tenant as not found, and it
// enforces optimistic locking by version.
package memory

import (
	"context"
	"sync"

	domain "github.com/anrror/Hiring/go/internal/interview/domain"
)

type SessionRepo struct {
	mu   sync.RWMutex
	rows map[string]map[string]*domain.Session // tenant -> id -> session
}

func NewSessionRepo() *SessionRepo {
	return &SessionRepo{rows: make(map[string]map[string]*domain.Session)}
}

// Save stores a clone of the aggregate. It emulates an optimistic lock: saving
// a version that is lower than the persisted one returns ErrVersionConflict.
func (r *SessionRepo) Save(_ context.Context, tenantID string, s *domain.Session) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rows[tenantID] == nil {
		r.rows[tenantID] = make(map[string]*domain.Session)
	}
	if existing := r.rows[tenantID][s.ID()]; existing != nil && existing.Version() > s.Version() {
		return domain.ErrVersionConflict
	}
	r.rows[tenantID][s.ID()] = clone(s)
	return nil
}

func (r *SessionRepo) FindByID(_ context.Context, tenantID, id string) (*domain.Session, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if bucket := r.rows[tenantID]; bucket != nil {
		if s, ok := bucket[id]; ok {
			return clone(s), nil
		}
	}
	return nil, domain.ErrNotFound
}

// FindByConsentTokenHash resolves a candidate consent link to its tenant and
// session. It mirrors the PostgreSQL narrow lookup: only the session whose
// stored token hash matches is returned, and only its tenant and id.
func (r *SessionRepo) FindByConsentTokenHash(_ context.Context, tokenHash string) (string, string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if tokenHash == "" {
		return "", "", domain.ErrNotFound
	}
	for tenantID, bucket := range r.rows {
		for _, s := range bucket {
			if s.ConsentTokenHash() == tokenHash {
				return tenantID, s.ID(), nil
			}
		}
	}
	return "", "", domain.ErrNotFound
}

func (r *SessionRepo) List(_ context.Context, tenantID string, limit int) ([]*domain.Session, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*domain.Session, 0, limit)
	for _, s := range r.rows[tenantID] {
		out = append(out, clone(s))
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func clone(s *domain.Session) *domain.Session {
	return domain.Rehydrate(domain.RehydrateInput{
		ID:                    s.ID(),
		TenantID:              s.TenantID(),
		Title:                 s.Title(),
		JobID:                 s.JobID(),
		Candidate:             s.Candidate(),
		Interviewer:           s.Interviewer(),
		Status:                s.Status(),
		RubricID:              s.RubricID(),
		Consent:               s.Consent(),
		Observers:             s.Observers(),
		ManualMode:            s.ManualMode(),
		ConsentTokenHash:      s.ConsentTokenHash(),
		ConsentTokenExpiresAt: s.ConsentTokenExpiresAt(),
		Version:               s.Version(),
		CreatedAt:             s.CreatedAt(),
		UpdatedAt:             s.UpdatedAt(),
	})
}
