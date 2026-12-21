package memory

import (
	"context"
	"strings"
	"sync"
	"time"

	domain "github.com/anrror/Hiring/go/internal/interview/domain"
)

// RubricRepo is the in-memory RubricRepository. It mirrors the PostgreSQL
// contract: another tenant's rubric is reported as not found and the stored
// aggregate is a clone so later mutations do not leak into the store.
type RubricRepo struct {
	mu   sync.RWMutex
	byID map[string]map[string]*domain.Rubric // tenant -> rubric id -> rubric
}

func NewRubricRepo() *RubricRepo {
	return &RubricRepo{byID: make(map[string]map[string]*domain.Rubric)}
}

func (r *RubricRepo) Save(_ context.Context, tenantID string, rubric *domain.Rubric) error {
	if strings.TrimSpace(tenantID) == "" || rubric == nil || rubric.TenantID() != tenantID {
		return domain.ErrRubricInvalid
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byID[tenantID] == nil {
		r.byID[tenantID] = map[string]*domain.Rubric{}
	}
	if cur := r.byID[tenantID][rubric.ID()]; cur != nil {
		// Same append-only contract as the PostgreSQL adapter: the incoming
		// aggregate must carry the stored versions unchanged and add exactly
		// one new version, and its base version must match the stored row.
		if rubric.BaseVersion() != cur.Version() {
			return domain.ErrVersionConflict
		}
		if !appendOnlyVersions(cur.Versions(), rubric.Versions()) {
			return domain.ErrVersionConflict
		}
	}
	r.byID[tenantID][rubric.ID()] = cloneRubric(rubric)
	return nil
}

// appendOnlyVersions reports whether next is prev plus exactly one appended
// version, with every previous version's id and competency ids unchanged.
func appendOnlyVersions(prev, next []domain.RubricVersion) bool {
	if len(next) != len(prev)+1 {
		return false
	}
	for i := range prev {
		if prev[i].ID != next[i].ID || prev[i].Version != next[i].Version || len(prev[i].Competencies) != len(next[i].Competencies) {
			return false
		}
		for j := range prev[i].Competencies {
			if prev[i].Competencies[j].ID != next[i].Competencies[j].ID {
				return false
			}
		}
	}
	return true
}

func (r *RubricRepo) FindByID(_ context.Context, tenantID, id string) (*domain.Rubric, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if rubric := r.byID[tenantID][id]; rubric != nil {
		return cloneRubric(rubric), nil
	}
	return nil, domain.ErrNotFound
}

func (r *RubricRepo) List(_ context.Context, tenantID string, limit int) ([]*domain.Rubric, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*domain.Rubric, 0, len(r.byID[tenantID]))
	for _, rubric := range r.byID[tenantID] {
		out = append(out, cloneRubric(rubric))
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func cloneRubric(r *domain.Rubric) *domain.Rubric {
	versions := r.Versions()
	out := make([]domain.RubricVersion, len(versions))
	for i, v := range versions {
		comps := make([]domain.Competency, len(v.Competencies))
		for j, c := range v.Competencies {
			anchors := make(map[int]string, len(c.Anchors))
			for k, text := range c.Anchors {
				anchors[k] = text
			}
			comps[j] = domain.Competency{ID: c.ID, Name: c.Name, Keywords: append([]string(nil), c.Keywords...), Anchors: anchors}
		}
		out[i] = domain.RubricVersion{ID: v.ID, Version: v.Version, Competencies: comps, CreatedAt: v.CreatedAt, CreatedBy: v.CreatedBy}
	}
	return domain.RehydrateRubric(r.ID(), r.TenantID(), r.Name(), r.Description(), out, r.Version(), r.CreatedAt(), r.UpdatedAt())
}

func versionsEqual(a, b []domain.RubricVersion) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Version != b[i].Version || len(a[i].Competencies) != len(b[i].Competencies) {
			return false
		}
		for j := range a[i].Competencies {
			ac, bc := a[i].Competencies[j], b[i].Competencies[j]
			if ac.ID != bc.ID || ac.Name != bc.Name || len(ac.Anchors) != len(bc.Anchors) {
				return false
			}
			for score, text := range ac.Anchors {
				if bc.Anchors[score] != text {
					return false
				}
			}
		}
	}
	return true
}

var (
	_ domain.RubricRepository = (*RubricRepo)(nil)
	_                         = time.Time{}
)
