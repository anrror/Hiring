package domain

import (
	"context"
	"errors"
)

// ErrNotFound is returned when an aggregate does not exist *within the tenant
// scope of the call*. Repositories must treat "not found" and "found but other
// tenant" identically to avoid cross-tenant existence leaks.
var ErrNotFound = errors.New("interview: not found")

// ErrVersionConflict is returned by Save when the optimistic-lock version does
// not match the persisted row. Callers should reload and retry the use case.
var ErrVersionConflict = errors.New("interview: version conflict")

// SessionRepository is a domain port. Every method takes tenantID first;
// production adapters additionally rely on PostgreSQL RLS. Returning a
// cross-tenant row is a security defect, and adapters must not allow it.
type SessionRepository interface {
	Save(ctx context.Context, tenantID string, s *Session) error
	FindByID(ctx context.Context, tenantID, id string) (*Session, error)
	List(ctx context.Context, tenantID string, limit int) ([]*Session, error)
	// FindByConsentTokenHash resolves a candidate consent link to its tenant and
	// session. The lookup happens before any tenant session exists, so adapters
	// expose only the row matching the presented token hash (PostgreSQL: the
	// narrow consent_link_lookup policy keyed by app.consent_token_hash). It
	// must never list sessions or return a row for a different hash.
	FindByConsentTokenHash(ctx context.Context, tokenHash string) (tenantID, sessionID string, err error)
}

// RubricRepository stores versioned scoring rubrics. Versions are append-only:
// Save persists the aggregate with its optimistic version, never editing a
// previously stored version in place.
type RubricRepository interface {
	Save(ctx context.Context, tenantID string, r *Rubric) error
	FindByID(ctx context.Context, tenantID, id string) (*Rubric, error)
	List(ctx context.Context, tenantID string, limit int) ([]*Rubric, error)
}

// TranscriptRepository stores versioned transcripts of interview sessions.
// Like SessionRepository every method takes tenantID first and production
// adapters additionally rely on PostgreSQL RLS.
type TranscriptRepository interface {
	// NextNumber returns the next version number for a session (1 if none).
	NextNumber(ctx context.Context, tenantID, sessionID string) (int, error)
	Save(ctx context.Context, tenantID string, t *Transcript) error
	// LatestBySession returns the highest-version transcript of a session, or
	// ErrTranscriptNotFound. Another tenant's session is not found.
	LatestBySession(ctx context.Context, tenantID, sessionID string) (*Transcript, error)
	// DeleteBySession deletes every transcript version of a session and returns
	// how many rows were removed. It is used by the consent-withdrawal cascade:
	// candidate speech must not survive withdrawn consent.
	DeleteBySession(ctx context.Context, tenantID, sessionID string) (int, error)
}
