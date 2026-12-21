// Package memory provides in-memory repositories for the recruiting context.
// It is the contract double for the PostgreSQL adapter: tenant scoping and
// "other tenant == not found" are enforced in every method.
package memory

import (
	"context"
	"sort"
	"strings"
	"sync"

	domain "github.com/anrror/Hiring/go/internal/recruiting/domain"
)

// Store holds all recruiting data. Repositories below share one Store and each
// implements exactly one domain port, matching how PostgreSQL adapters will be
// split per repository.
type Store struct {
	mu           sync.RWMutex
	jobs         map[string]map[string]*domain.Job
	candidates   map[string]map[string]*domain.Candidate
	applications map[string]map[string]*domain.Application
	offers       map[string]map[string]*domain.Offer
	consents     map[string]map[string]*domain.ApplicantConsent // tenant -> consent id -> consent
}

func NewStore() *Store {
	return &Store{
		jobs:         map[string]map[string]*domain.Job{},
		candidates:   map[string]map[string]*domain.Candidate{},
		applications: map[string]map[string]*domain.Application{},
		offers:       map[string]map[string]*domain.Offer{},
		consents:     map[string]map[string]*domain.ApplicantConsent{},
	}
}

// JobRepo implements domain.JobRepository.
type JobRepo struct{ s *Store }

func (s *Store) Jobs() *JobRepo { return &JobRepo{s: s} }

func (r *JobRepo) Save(_ context.Context, tenantID string, j *domain.Job) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if r.s.jobs[tenantID] == nil {
		r.s.jobs[tenantID] = map[string]*domain.Job{}
	}
	if cur := r.s.jobs[tenantID][j.ID()]; cur != nil && cur.Version() > j.Version() {
		return domain.ErrVersionConflict
	}
	r.s.jobs[tenantID][j.ID()] = j
	return nil
}

func (r *JobRepo) FindByID(_ context.Context, tenantID, id string) (*domain.Job, error) {
	r.s.mu.RLock()
	defer r.s.mu.RUnlock()
	if j := r.s.jobs[tenantID][id]; j != nil {
		return j, nil
	}
	return nil, domain.ErrNotFound
}

func (r *JobRepo) List(_ context.Context, tenantID string, limit int) ([]*domain.Job, error) {
	r.s.mu.RLock()
	defer r.s.mu.RUnlock()
	out := make([]*domain.Job, 0, limit)
	for _, j := range r.s.jobs[tenantID] {
		out = append(out, j)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// ListPublic returns only recruiting jobs (the public careers surface must not
// expose drafts, paused or closed jobs), most recently updated first. The
// caller's limit is honoured after filtering, so hidden jobs never crowd out
// visible ones.
func (r *JobRepo) ListPublic(_ context.Context, tenantID string, limit int) ([]*domain.Job, error) {
	r.s.mu.RLock()
	defer r.s.mu.RUnlock()
	out := make([]*domain.Job, 0, limit)
	for _, j := range r.s.jobs[tenantID] {
		if j.Status() != domain.JobRecruiting {
			continue
		}
		out = append(out, j)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt().After(out[j].UpdatedAt()) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// CandidateRepo implements domain.CandidateRepository.
type CandidateRepo struct{ s *Store }

func (s *Store) Candidates() *CandidateRepo { return &CandidateRepo{s: s} }

func (r *CandidateRepo) Save(_ context.Context, tenantID string, c *domain.Candidate) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if r.s.candidates[tenantID] == nil {
		r.s.candidates[tenantID] = map[string]*domain.Candidate{}
	}
	r.s.candidates[tenantID][c.ID()] = c
	return nil
}

// FindByEmail returns the tenant's candidate with this email (case-insensitive),
// or ErrNotFound. Another tenant's candidate is invisible.
func (r *CandidateRepo) FindByEmail(_ context.Context, tenantID, email string) (*domain.Candidate, error) {
	r.s.mu.RLock()
	defer r.s.mu.RUnlock()
	want := strings.ToLower(strings.TrimSpace(email))
	if want == "" {
		return nil, domain.ErrNotFound
	}
	for _, c := range r.s.candidates[tenantID] {
		if strings.ToLower(c.Email()) == want {
			return c, nil
		}
	}
	return nil, domain.ErrNotFound
}

// FindByID returns the tenant's candidate by id, or ErrNotFound. Another
// tenant's candidate is invisible.
func (r *CandidateRepo) FindByID(_ context.Context, tenantID, id string) (*domain.Candidate, error) {
	r.s.mu.RLock()
	defer r.s.mu.RUnlock()
	if c := r.s.candidates[tenantID][id]; c != nil {
		return c, nil
	}
	return nil, domain.ErrNotFound
}

// ApplicationRepo implements domain.ApplicationRepository.
type ApplicationRepo struct{ s *Store }

func (s *Store) Applications() *ApplicationRepo { return &ApplicationRepo{s: s} }

func (r *ApplicationRepo) Save(_ context.Context, tenantID string, a *domain.Application) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if r.s.applications[tenantID] == nil {
		r.s.applications[tenantID] = map[string]*domain.Application{}
	}
	r.s.applications[tenantID][a.ID()] = a
	return nil
}

func (r *ApplicationRepo) FindByID(_ context.Context, tenantID, id string) (*domain.Application, error) {
	r.s.mu.RLock()
	defer r.s.mu.RUnlock()
	if a := r.s.applications[tenantID][id]; a != nil {
		return a, nil
	}
	return nil, domain.ErrNotFound
}

// FindByJobCandidate returns the candidate's application for a job, or
// ErrNotFound. Used by the public flow to reject duplicates with a stable 409.
func (r *ApplicationRepo) FindByJobCandidate(_ context.Context, tenantID, jobID, candidateID string) (*domain.Application, error) {
	r.s.mu.RLock()
	defer r.s.mu.RUnlock()
	for _, a := range r.s.applications[tenantID] {
		if a.JobID() == jobID && a.CandidateID() == candidateID {
			return a, nil
		}
	}
	return nil, domain.ErrNotFound
}

// OfferRepo implements domain.OfferRepository.
type OfferRepo struct{ s *Store }

func (s *Store) Offers() *OfferRepo { return &OfferRepo{s: s} }

func (r *OfferRepo) Save(_ context.Context, tenantID string, o *domain.Offer) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if r.s.offers[tenantID] == nil {
		r.s.offers[tenantID] = map[string]*domain.Offer{}
	}
	r.s.offers[tenantID][o.ID()] = o
	return nil
}

func (r *OfferRepo) FindByID(_ context.Context, tenantID, id string) (*domain.Offer, error) {
	r.s.mu.RLock()
	defer r.s.mu.RUnlock()
	if o := r.s.offers[tenantID][id]; o != nil {
		return o, nil
	}
	return nil, domain.ErrNotFound
}

// ConsentRepo implements domain.ConsentRepository. Consent rows are append-only:
// a duplicate (same application and text version) is ErrDuplicate, never an
// overwrite; there is no update or delete.
type ConsentRepo struct{ s *Store }

func (s *Store) Consents() *ConsentRepo { return &ConsentRepo{s: s} }

func (r *ConsentRepo) Save(_ context.Context, tenantID string, c *domain.ApplicantConsent) error {
	if c == nil || c.TenantID() != tenantID {
		return domain.ErrInvalidInput
	}
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if r.s.consents[tenantID] == nil {
		r.s.consents[tenantID] = map[string]*domain.ApplicantConsent{}
	}
	for _, existing := range r.s.consents[tenantID] {
		if existing.ApplicationID() == c.ApplicationID() && existing.TextVersion() == c.TextVersion() {
			return domain.ErrDuplicate
		}
	}
	r.s.consents[tenantID][c.ID()] = c
	return nil
}
