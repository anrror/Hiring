// Package domain is the Evidence bounded context: evaluation scorecards, the
// interview-evidence items, human review and immutable submission. AI output
// is always a draft and can never produce a hire/reject decision.
package domain

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anrror/Hiring/go/internal/platform/ddd"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
)

var (
	ErrInvalidInput      = errors.New("evidence: invalid input")
	ErrInvalidTransition = errors.New("evidence: invalid transition")
	ErrEvidenceMismatch  = errors.New("evidence: quote not found in transcript")
	ErrUnreviewedItems   = errors.New("evidence: all items must be reviewed before submit")
	ErrAlreadySubmitted  = errors.New("evidence: scorecard already submitted")
	ErrAIForbidden       = errors.New("evidence: AI cannot submit final scorecard")
)

// EvaluationStatus is the scorecard lifecycle.
type EvaluationStatus string

const (
	EvalDraft     EvaluationStatus = "draft"
	EvalInReview  EvaluationStatus = "in_review"
	EvalSubmitted EvaluationStatus = "submitted"
)

// EvidenceQuote is a candidate quotation tied to a transcript with a timestamp
// and a competency. The quote must be verbatim; the application layer verifies
// it against the transcript before accepting an AI draft.
type EvidenceQuote struct {
	Text    string
	StartMs int
	EndMs   int
	Speaker string // "candidate" for AI evidence; interviewer evidence is stripped
}

// EvidenceItem is one AI-extracted evidence item for a competency.
type EvidenceItem struct {
	CompetencyID string
	Quote        EvidenceQuote
	Confidence   float64 // 0..1
	Source       string  // "ai" | "human"
}

// EvaluationItem is one competency score with evidence and optional human
// review. AI drafts have Score == 0; human must set 1..5.
type EvaluationItem struct {
	CompetencyID string
	AIItems      []EvidenceItem
	HumanItems   []EvidenceItem
	AIComment    string
	HumanComment string
	AIScore      int // 0 = no AI suggestion
	Score        int // final human score, 0 until reviewed
	Reviewed     bool
	ReviewedBy   string
	ReviewedAt   *time.Time
}

// Evaluation is the aggregate root for a scorecard.
type Evaluation struct {
	ddd.Aggregate
	id          string
	tenantID    string
	sessionID   string
	rubricID    string
	rubricVers  int
	status      EvaluationStatus
	items       []EvaluationItem
	summary     string
	submittedBy string
	submittedAt *time.Time
	createdAt   time.Time
	updatedAt   time.Time
}

// CreateDraft creates an empty AI draft scorecard for an interview session.
// Competency ids are supplied by the application from the pinned rubric
// version; the aggregate never changes the rubric.
func CreateDraft(tenantID, sessionID, rubricID string, rubricVersion int, competencyIDs []string, now time.Time) (*Evaluation, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(sessionID) == "" {
		return nil, fmt.Errorf("%w: tenant and session required", ErrInvalidInput)
	}
	if len(competencyIDs) == 0 {
		return nil, fmt.Errorf("%w: at least one competency required", ErrInvalidInput)
	}
	seen := map[string]bool{}
	items := make([]EvaluationItem, 0, len(competencyIDs))
	for _, id := range competencyIDs {
		if strings.TrimSpace(id) == "" || seen[id] {
			return nil, fmt.Errorf("%w: competency ids must be non-empty and unique", ErrInvalidInput)
		}
		seen[id] = true
		items = append(items, EvaluationItem{CompetencyID: id})
	}
	e := &Evaluation{Aggregate: ddd.NewAggregate(), id: idgen.New("eval"), tenantID: tenantID,
		sessionID: sessionID, rubricID: rubricID, rubricVers: rubricVersion, status: EvalDraft,
		items: items, createdAt: now, updatedAt: now}
	e.Raise("evidence.evaluation_draft_created", now, map[string]any{"evaluation_id": e.id, "session_id": sessionID})
	return e, nil
}

func Rehydrate(id, tenantID, sessionID, rubricID string, rubricVersion int, status EvaluationStatus, items []EvaluationItem, summary, submittedBy string, submittedAt *time.Time, version int, createdAt, updatedAt time.Time) *Evaluation {
	e := &Evaluation{Aggregate: ddd.NewAggregate(), id: id, tenantID: tenantID, sessionID: sessionID, rubricID: rubricID, rubricVers: rubricVersion,
		status: status, items: items, summary: summary, submittedBy: submittedBy, submittedAt: submittedAt,
		createdAt: createdAt, updatedAt: updatedAt}
	e.Restore(version)
	return e
}

func (e *Evaluation) ID() string               { return e.id }
func (e *Evaluation) TenantID() string         { return e.tenantID }
func (e *Evaluation) SessionID() string        { return e.sessionID }
func (e *Evaluation) RubricID() string         { return e.rubricID }
func (e *Evaluation) Status() EvaluationStatus { return e.status }
func (e *Evaluation) Items() []EvaluationItem  { return append([]EvaluationItem(nil), e.items...) }
func (e *Evaluation) RubricVersion() int       { return e.rubricVers }
func (e *Evaluation) Summary() string          { return e.summary }
func (e *Evaluation) SubmittedBy() string      { return e.submittedBy }
func (e *Evaluation) SubmittedAt() *time.Time  { return e.submittedAt }
func (e *Evaluation) CreatedAt() time.Time     { return e.createdAt }
func (e *Evaluation) UpdatedAt() time.Time     { return e.updatedAt }

// AttachAIDraft fills a competency's AI-suggested evidence. It only works while
// the scorecard is a draft and cannot set a final score.
func (e *Evaluation) AttachAIDraft(competencyID, comment string, aiScore int, items []EvidenceItem, now time.Time) error {
	if e.status != EvalDraft && e.status != EvalInReview {
		return ErrInvalidTransition
	}
	for i := range e.items {
		if e.items[i].CompetencyID != competencyID {
			continue
		}
		if aiScore < 0 || aiScore > 5 {
			return fmt.Errorf("%w: ai score must be 0..5", ErrInvalidInput)
		}
		clean := make([]EvidenceItem, 0, len(items))
		for _, it := range items {
			if it.Source == "" {
				it.Source = "ai"
			}
			it.Confidence = math.Max(0, math.Min(1, it.Confidence))
			clean = append(clean, it)
		}
		e.items[i].AIItems = clean
		e.items[i].AIComment = comment
		e.items[i].AIScore = aiScore
		e.updatedAt = now
		e.Raise("evidence.ai_draft_attached", now, map[string]any{"evaluation_id": e.id, "competency_id": competencyID})
		return nil
	}
	return fmt.Errorf("%w: competency %q not in scorecard", ErrInvalidInput, competencyID)
}

// ReviewItem records a human score and review flag. Human evidence may be
// attached; review is per item.
func (e *Evaluation) ReviewItem(competencyID string, score int, comment string, humanItems []EvidenceItem, reviewer string, now time.Time) error {
	if e.status == EvalSubmitted {
		return ErrAlreadySubmitted
	}
	if score < 1 || score > 5 {
		return fmt.Errorf("%w: score must be 1..5", ErrInvalidInput)
	}
	if strings.TrimSpace(reviewer) == "" {
		return fmt.Errorf("%w: reviewer required", ErrInvalidInput)
	}
	for i := range e.items {
		if e.items[i].CompetencyID != competencyID {
			continue
		}
		clean := make([]EvidenceItem, 0, len(humanItems))
		for _, it := range humanItems {
			if it.Source == "" {
				it.Source = "human"
			}
			clean = append(clean, it)
		}
		e.items[i].Score = score
		e.items[i].HumanComment = comment
		e.items[i].HumanItems = clean
		e.items[i].Reviewed = true
		e.items[i].ReviewedBy = reviewer
		e.items[i].ReviewedAt = &now
		e.status = EvalInReview
		e.updatedAt = now
		e.Raise("evidence.item_reviewed", now, map[string]any{"evaluation_id": e.id, "competency_id": competencyID})
		return nil
	}
	return fmt.Errorf("%w: competency %q not in scorecard", ErrInvalidInput, competencyID)
}

// Submit finalises the scorecard. All items must be reviewed by a human.
func (e *Evaluation) Submit(submitter string, summary string, now time.Time) error {
	if e.status == EvalSubmitted {
		return ErrAlreadySubmitted
	}
	if strings.TrimSpace(submitter) == "" {
		return fmt.Errorf("%w: submitter required", ErrInvalidInput)
	}
	for _, it := range e.items {
		if !it.Reviewed || it.Score < 1 || it.Score > 5 {
			return fmt.Errorf("%w: %s", ErrUnreviewedItems, it.CompetencyID)
		}
	}
	e.status = EvalSubmitted
	e.submittedBy = submitter
	e.submittedAt = &now
	e.summary = summary
	e.updatedAt = now
	e.Raise("evidence.evaluation_submitted", now, map[string]any{"evaluation_id": e.id, "session_id": e.sessionID})
	return nil
}

// EnsureQuoteVerbatim verifies that quote text occurs in the transcript text.
// Application code must call this for every AI evidence quote before attaching.
func (e *Evaluation) EnsureQuoteVerbatim(quote, transcriptText string) error {
	q := strings.TrimSpace(quote)
	if q == "" {
		return fmt.Errorf("%w: empty quote", ErrEvidenceMismatch)
	}
	if !strings.Contains(transcriptText, q) {
		return fmt.Errorf("%w: %s", ErrEvidenceMismatch, q)
	}
	return nil
}

// ValidateCommentBounds protects against runaway model output.
func ValidateCommentBounds(s string) error {
	if utf8.RuneCountInString(s) > 4000 {
		return fmt.Errorf("%w: comment too long", ErrInvalidInput)
	}
	return nil
}
