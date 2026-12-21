package domain

import (
	"context"
	"errors"
)

var (
	ErrNotFound        = errors.New("evidence: not found")
	ErrVersionConflict = errors.New("evidence: version conflict")
	// ErrEvaluationExists is reported when the session already has a
	// scorecard. A session has exactly one live scorecard: the Node product
	// refuses a second evaluation for the same session and so does the Go
	// application (409 EVALUATION_EXISTS). Consent withdrawal deletes the
	// scorecard, so a later draft after new consent is allowed.
	ErrEvaluationExists = errors.New("evidence: session already has a scorecard")
)

type EvaluationRepository interface {
	Save(ctx context.Context, tenantID string, e *Evaluation) error
	FindByID(ctx context.Context, tenantID, id string) (*Evaluation, error)
	FindBySession(ctx context.Context, tenantID, sessionID string) (*Evaluation, error)
	// DeleteBySession removes every scorecard derived from a session. It is
	// used when the candidate withdraws consent: AI-derived evidence must be
	// deleted, while the audit chain keeps the withdrawal record. It returns
	// the number of deleted scorecards.
	DeleteBySession(ctx context.Context, tenantID, sessionID string) (int, error)
}
