package domain

import (
	"context"
	"errors"
)

var (
	ErrNotFound        = errors.New("recruiting: not found")
	ErrVersionConflict = errors.New("recruiting: version conflict")
)

// JobRepository is the domain port. Tenant is always explicit; adapters must
// mirror RLS and treat another tenant's row as not found.
type JobRepository interface {
	Save(ctx context.Context, tenantID string, j *Job) error
	FindByID(ctx context.Context, tenantID, id string) (*Job, error)
	List(ctx context.Context, tenantID string, limit int) ([]*Job, error)
	// ListPublic returns only recruiting jobs: the public careers surface must
	// never expose drafts, paused or closed jobs. Ordering is most recent first.
	ListPublic(ctx context.Context, tenantID string, limit int) ([]*Job, error)
}

type CandidateRepository interface {
	Save(ctx context.Context, tenantID string, c *Candidate) error
	// FindByEmail returns the tenant's candidate with this email, or
	// ErrNotFound. The public careers flow uses it to reuse an existing
	// candidate instead of creating a duplicate person on every application.
	FindByEmail(ctx context.Context, tenantID, email string) (*Candidate, error)
	// FindByID returns the tenant's candidate by id, or ErrNotFound. The
	// interview-invite orchestration uses it to read the candidate name and
	// email for the invitation message.
	FindByID(ctx context.Context, tenantID, id string) (*Candidate, error)
}

type ApplicationRepository interface {
	Save(ctx context.Context, tenantID string, a *Application) error
	FindByID(ctx context.Context, tenantID, id string) (*Application, error)
	// FindByJobCandidate returns ErrNotFound when the candidate has no
	// application for the job. The public flow uses it to reject duplicates
	// with a stable 409 before writing.
	FindByJobCandidate(ctx context.Context, tenantID, jobID, candidateID string) (*Application, error)
}

// ConsentRepository stores public-application privacy consent records. Consent
// is append-only: there is no Update or Delete, matching the append-only audit
// discipline. A duplicate consent for the same application and text version is
// reported as ErrDuplicate.
type ConsentRepository interface {
	Save(ctx context.Context, tenantID string, c *ApplicantConsent) error
}

type OfferRepository interface {
	Save(ctx context.Context, tenantID string, o *Offer) error
	FindByID(ctx context.Context, tenantID, id string) (*Offer, error)
}
