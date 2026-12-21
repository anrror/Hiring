package memory

import (
	"context"
	"strings"
	"sync"

	domain "github.com/anrror/Hiring/go/internal/interview/domain"
)

// TranscriptRepo is the in-memory TranscriptRepository. It mirrors the
// PostgreSQL adapter: another tenant's transcript is reported as not found and
// the newest version wins.
type TranscriptRepo struct {
	mu   sync.RWMutex
	rows map[string][]*domain.Transcript // tenant -> transcripts in insertion order
}

func NewTranscriptRepo() *TranscriptRepo {
	return &TranscriptRepo{rows: make(map[string][]*domain.Transcript)}
}

func (r *TranscriptRepo) NextNumber(_ context.Context, tenantID, sessionID string) (int, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	max := 0
	for _, t := range r.rows[tenantID] {
		if t.SessionID() == sessionID && t.Number() > max {
			max = t.Number()
		}
	}
	return max + 1, nil
}

func (r *TranscriptRepo) Save(_ context.Context, tenantID string, t *domain.Transcript) error {
	if strings.TrimSpace(tenantID) == "" || t == nil {
		return domain.ErrTranscriptInvalid
	}
	if t.TenantID() != tenantID {
		// A cross-tenant aggregate must never be persisted into this tenant.
		return domain.ErrTranscriptInvalid
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, existing := range r.rows[tenantID] {
		if existing.ID() == t.ID() {
			if t.Version() < existing.Version() {
				return domain.ErrVersionConflict
			}
			r.rows[tenantID][i] = t
			return nil
		}
	}
	r.rows[tenantID] = append(r.rows[tenantID], t)
	return nil
}

func (r *TranscriptRepo) LatestBySession(_ context.Context, tenantID, sessionID string) (*domain.Transcript, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var latest *domain.Transcript
	for _, t := range r.rows[tenantID] {
		if t.SessionID() == sessionID && (latest == nil || t.Number() > latest.Number()) {
			latest = t
		}
	}
	if latest == nil {
		return nil, domain.ErrTranscriptNotFound
	}
	return latest, nil
}

// DeleteBySession removes every transcript version of the session.
func (r *TranscriptRepo) DeleteBySession(_ context.Context, tenantID, sessionID string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	kept := r.rows[tenantID][:0]
	removed := 0
	for _, t := range r.rows[tenantID] {
		if t.SessionID() == sessionID {
			removed++
			continue
		}
		kept = append(kept, t)
	}
	r.rows[tenantID] = kept
	return removed, nil
}

var _ domain.TranscriptRepository = (*TranscriptRepo)(nil)
