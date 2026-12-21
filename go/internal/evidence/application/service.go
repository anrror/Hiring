// Package application holds Evidence use cases. AI drafts are attached only
// through AttachAIDraft; final scores are set only by human review; submission
// requires every competency reviewed.
package application

import (
	"context"
	"errors"
	"time"

	domain "github.com/anrror/Hiring/go/internal/evidence/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
)

// ConsentReader is the narrow port Evidence uses to check the candidate's
// per-purpose AI consent. The composition root adapts the Interview context to
// it; Evidence never imports Interview. MustAllowAI returns an error when the
// ai_evaluate purpose is not granted (declined, withdrawn or never granted).
type ConsentReader interface {
	MustAllowAI(ctx context.Context, sessionID string) error
}

// SessionAccess is the narrow port Evidence uses to enforce that the caller
// may see (and for human review, modify) the interview a scorecard belongs to.
// Auditors never read interview content; observers see only sessions they were
// granted; interviewers see and review only the sessions they conduct. Admins
// and recruiters cover the whole tenant. Without it (isolated unit tests) role
// checks are limited to the role guard of the use case.
type SessionAccess interface {
	CanReadSession(ctx context.Context, sessionID string) error
	CanWriteSession(ctx context.Context, sessionID string) error
}

// TranscriptReader is the narrow port Evidence uses to obtain the stored
// transcript of a session. The composition root adapts the Interview context's
// stored transcript to it. Reading the transcript from storage (rather than
// accepting it in the request) is what makes the verbatim-quote check
// meaningful: a caller can no longer invent the text a quote is checked against.
// It returns the final transcript's text and its version.
type TranscriptReader interface {
	TranscriptText(ctx context.Context, sessionID string) (text string, version int, err error)
}

// RubricReader is the narrow port Evidence uses to resolve the competencies of
// one immutable rubric version. The composition root adapts the Interview
// context to it. When wired, a scorecard draft's competency ids must belong to
// the pinned rubric version, so a scorecard cannot invent competencies that no
// rubric defines.
type RubricReader interface {
	CompetencyIDs(ctx context.Context, rubricID string, version int) ([]string, error)
}

type Service struct {
	repo       domain.EvaluationRepository
	bus        events.Bus
	clock      clock.Clock
	consent    ConsentReader
	transcript TranscriptReader
	rubric     RubricReader
	sessions   SessionAccess
}

type Options struct {
	Repo       domain.EvaluationRepository
	Bus        events.Bus
	Clock      clock.Clock
	Consent    ConsentReader
	Transcript TranscriptReader
	Rubric     RubricReader
	Sessions   SessionAccess
}

func NewService(o Options) *Service {
	clk := o.Clock
	if clk == nil {
		clk = clock.System{}
	}
	return &Service{repo: o.Repo, bus: o.Bus, clock: clk, consent: o.Consent, transcript: o.Transcript, rubric: o.Rubric, sessions: o.Sessions}
}

// WithConsentReader enables the ai_evaluate consent gate. Without it (unit
// tests/dev wiring), drafts can be created directly.
func (s *Service) WithConsentReader(c ConsentReader) *Service {
	s.consent = c
	return s
}

// CreateDraft starts an AI scorecard draft for a session. Only recruiters and
// admins may trigger AI evaluation. A session has exactly one live scorecard:
// creating a second one is refused with 409 EVALUATION_EXISTS (the Node product
// refuses the same way). Consent withdrawal deletes the scorecard, so a new
// draft after fresh consent is still possible.
func (s *Service) CreateDraft(ctx context.Context, req CreateDraftRequest) (*EvaluationView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	if s.consent != nil {
		if err := s.consent.MustAllowAI(ctx, req.SessionID); err != nil {
			return nil, err
		}
	}
	// Pin the scorecard to a rubric that actually exists in this tenant. When a
	// rubric reader is wired (all composed systems), every requested competency
	// must belong to the requested immutable version; unknown ids are rejected
	// instead of silently producing a scorecard no rubric defines.
	if s.rubric != nil {
		known, err := s.rubric.CompetencyIDs(ctx, req.RubricID, req.RubricVersion)
		if err != nil {
			return nil, err
		}
		allowed := make(map[string]bool, len(known))
		for _, id := range known {
			allowed[id] = true
		}
		if len(req.CompetencyIDs) == 0 {
			return nil, apperr.Invalid("competency_ids is required")
		}
		for _, id := range req.CompetencyIDs {
			if !allowed[id] {
				return nil, apperr.Invalid("competency " + id + " is not part of the pinned rubric version")
			}
		}
	}
	if existing, err := s.repo.FindBySession(ctx, string(tid), req.SessionID); err == nil && existing != nil {
		return nil, apperr.ConflictCode("EVALUATION_EXISTS", "this session already has a scorecard; review it instead")
	} else if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, mapErr(err)
	}
	e, err := domain.CreateDraft(string(tid), req.SessionID, req.RubricID, req.RubricVersion, req.CompetencyIDs, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := s.repo.Save(ctx, string(tid), e); err != nil {
		return nil, mapErr(err)
	}
	if err := s.publish(ctx, string(tid), e); err != nil {
		return nil, err
	}
	return toView(e), nil
}

// GetEvaluation returns one scorecard with its full review state: each item's
// AI and human scores, comments, evidence items and reviewer, plus the summary
// and submission record. The caller must be allowed to read the interview the
// scorecard belongs to (auditors never read interview content; observers only
// sessions they were granted; interviewers only sessions they conduct; admins
// and recruiters the whole tenant).
func (s *Service) GetEvaluation(ctx context.Context, evalID string) (*EvaluationView, error) {
	_, tid, err := auth.Guard(ctx)
	if err != nil {
		return nil, err
	}
	e, err := s.repo.FindByID(ctx, string(tid), evalID)
	if err != nil {
		return nil, mapErr(err)
	}
	if s.sessions != nil {
		if err := s.sessions.CanReadSession(ctx, e.SessionID()); err != nil {
			return nil, err
		}
	}
	return toView(e), nil
}

// AttachAIDraft attaches AI evidence. Every quote is verified verbatim against
// the stored transcript of the evaluation session. When a TranscriptReader is
// wired (all composed systems), the caller cannot supply the transcript text:
// the quote must appear in the transcript that was actually recorded and stored
// for that session. Without a reader (isolated unit tests), the supplied text
// is used.
func (s *Service) AttachAIDraft(ctx context.Context, evalID, competencyID, comment string, aiScore int, items []domain.EvidenceItem, transcriptText string) (*EvaluationView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	e, err := s.repo.FindByID(ctx, string(tid), evalID)
	if err != nil {
		return nil, mapErr(err)
	}
	// AI evidence is derived from candidate content and requires the
	// ai_evaluate consent purpose at the time it is attached, not only when the
	// draft was created (consent may have been withdrawn in between).
	if s.consent != nil {
		if err := s.consent.MustAllowAI(ctx, e.SessionID()); err != nil {
			return nil, err
		}
	}
	if s.transcript != nil {
		text, _, err := s.transcript.TranscriptText(ctx, e.SessionID())
		if err != nil {
			return nil, err
		}
		transcriptText = text
	}
	if transcriptText == "" {
		return nil, apperr.Conflict("no final transcript is available for this session")
	}
	for _, it := range items {
		if err := e.EnsureQuoteVerbatim(it.Quote.Text, transcriptText); err != nil {
			return nil, apperr.Invalid("evidence quote must be verbatim from the candidate transcript")
		}
	}
	if err := domain.ValidateCommentBounds(comment); err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := e.AttachAIDraft(competencyID, comment, aiScore, items, s.clock.Now()); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.repo.Save(ctx, string(tid), e); err != nil {
		return nil, mapErr(err)
	}
	if err := s.publish(ctx, string(tid), e); err != nil {
		return nil, err
	}
	return toView(e), nil
}

// ReviewItem records a human score and review flag. Admins and recruiters may
// review any scorecard in their tenant; an interviewer may review only a
// session they conduct (the same rule the Node product applies). Observers,
// auditors and machine credentials are refused.
func (s *Service) ReviewItem(ctx context.Context, evalID, competencyID string, score int, comment string, items []domain.EvidenceItem) (*EvaluationView, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter, auth.RoleInterviewer)
	if err != nil {
		return nil, err
	}
	e, err := s.repo.FindByID(ctx, string(tid), evalID)
	if err != nil {
		return nil, mapErr(err)
	}
	if s.sessions != nil {
		if err := s.sessions.CanWriteSession(ctx, e.SessionID()); err != nil {
			return nil, err
		}
	}
	if err := domain.ValidateCommentBounds(comment); err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := e.ReviewItem(competencyID, score, comment, items, p.UserID, s.clock.Now()); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.repo.Save(ctx, string(tid), e); err != nil {
		return nil, mapErr(err)
	}
	if err := s.publish(ctx, string(tid), e); err != nil {
		return nil, err
	}
	return toView(e), nil
}

// Submit finalises the scorecard after every competency has been reviewed.
// Admins and recruiters may submit any scorecard; an interviewer only one for
// a session they conduct.
func (s *Service) Submit(ctx context.Context, evalID, summary string) (*EvaluationView, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter, auth.RoleInterviewer)
	if err != nil {
		return nil, err
	}
	e, err := s.repo.FindByID(ctx, string(tid), evalID)
	if err != nil {
		return nil, mapErr(err)
	}
	if s.sessions != nil {
		if err := s.sessions.CanWriteSession(ctx, e.SessionID()); err != nil {
			return nil, err
		}
	}
	if err := domain.ValidateCommentBounds(summary); err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := e.Submit(p.UserID, summary, s.clock.Now()); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.repo.Save(ctx, string(tid), e); err != nil {
		return nil, mapErr(err)
	}
	if err := s.publish(ctx, string(tid), e); err != nil {
		return nil, err
	}
	return toView(e), nil
}

// PurgeForSession deletes every scorecard derived from a session. It is a
// system reaction to consent withdrawal (not a user-facing use case): the
// candidate's AI evidence must not survive withdrawn consent. The audit chain
// is append-only and retains the withdrawal record.
func (s *Service) PurgeForSession(ctx context.Context, tenantID, sessionID string) (int, error) {
	if tenantID == "" || sessionID == "" {
		return 0, apperr.Invalid("tenant and session are required")
	}
	return s.repo.DeleteBySession(ctx, tenantID, sessionID)
}

func (s *Service) publish(ctx context.Context, tenantID string, e *domain.Evaluation) error {
	if s.bus == nil {
		e.ClearEvents()
		return nil
	}
	for _, ev := range e.Events() {
		env := events.Envelope{TenantID: tenantID, Name: ev.Name, OccurredAt: ev.OccurredAt, Payload: ev.Payload, Metadata: auth.EventMetadata(ctx)}
		if err := s.bus.Publish(ctx, env); err != nil {
			return apperr.Internal(err)
		}
	}
	e.ClearEvents()
	return nil
}

func mapErr(err error) error {
	if errors.Is(err, domain.ErrNotFound) {
		return apperr.NotFound("evaluation not found")
	}
	if errors.Is(err, domain.ErrEvaluationExists) {
		return apperr.ConflictCode("EVALUATION_EXISTS", "this session already has a scorecard")
	}
	if errors.Is(err, domain.ErrVersionConflict) {
		return apperr.Conflict("evaluation modified concurrently")
	}
	return apperr.Internal(err)
}

func mapDomainErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrEvidenceMismatch):
		return apperr.Invalid("evidence quote must be verbatim")
	case errors.Is(err, domain.ErrUnreviewedItems):
		return apperr.Conflict("all competencies must be reviewed before submission")
	case errors.Is(err, domain.ErrAlreadySubmitted):
		return apperr.Conflict("scorecard already submitted")
	case errors.Is(err, domain.ErrAIForbidden):
		return apperr.Forbidden("AI cannot submit a final scorecard")
	case errors.Is(err, domain.ErrInvalidTransition):
		return apperr.Conflict(err.Error())
	case errors.Is(err, domain.ErrInvalidInput):
		return apperr.Invalid(err.Error())
	default:
		return apperr.Invalid(err.Error())
	}
}

type CreateDraftRequest struct {
	SessionID     string
	RubricID      string
	RubricVersion int
	CompetencyIDs []string
}

type EvaluationView struct {
	ID            string     `json:"id"`
	SessionID     string     `json:"session_id"`
	RubricID      string     `json:"rubric_id"`
	RubricVersion int        `json:"rubric_version"`
	Status        string     `json:"status"`
	Summary       string     `json:"summary,omitempty"`
	SubmittedBy   string     `json:"submitted_by,omitempty"`
	SubmittedAt   *time.Time `json:"submitted_at,omitempty"`
	Items         []ItemView `json:"items"`
}

// ItemView is one competency of the scorecard as a reviewer needs it: AI
// suggestion plus evidence quotes, the human review, and who reviewed it.
type ItemView struct {
	CompetencyID string         `json:"competency_id"`
	Score        int            `json:"score"`
	Reviewed     bool           `json:"reviewed"`
	AIScore      int            `json:"ai_score"`
	AIComment    string         `json:"ai_comment,omitempty"`
	HumanComment string         `json:"human_comment,omitempty"`
	ReviewedBy   string         `json:"reviewed_by,omitempty"`
	ReviewedAt   *time.Time     `json:"reviewed_at,omitempty"`
	AIItems      []EvidenceView `json:"ai_items,omitempty"`
	HumanItems   []EvidenceView `json:"human_items,omitempty"`
}

// EvidenceView is one evidence quote with its transcript anchor.
type EvidenceView struct {
	Text       string  `json:"text"`
	StartMs    int     `json:"start_ms"`
	EndMs      int     `json:"end_ms"`
	Speaker    string  `json:"speaker,omitempty"`
	Confidence float64 `json:"confidence,omitempty"`
	Source     string  `json:"source,omitempty"`
}

func toEvidenceViews(items []domain.EvidenceItem) []EvidenceView {
	if len(items) == 0 {
		return nil
	}
	out := make([]EvidenceView, 0, len(items))
	for _, it := range items {
		out = append(out, EvidenceView{
			Text: it.Quote.Text, StartMs: it.Quote.StartMs, EndMs: it.Quote.EndMs,
			Speaker: it.Quote.Speaker, Confidence: it.Confidence, Source: it.Source,
		})
	}
	return out
}

func toView(e *domain.Evaluation) *EvaluationView {
	v := &EvaluationView{
		ID: e.ID(), SessionID: e.SessionID(), RubricID: e.RubricID(), RubricVersion: e.RubricVersion(),
		Status: string(e.Status()), Summary: e.Summary(), SubmittedBy: e.SubmittedBy(), SubmittedAt: e.SubmittedAt(),
	}
	for _, it := range e.Items() {
		v.Items = append(v.Items, ItemView{
			CompetencyID: it.CompetencyID, Score: it.Score, Reviewed: it.Reviewed, AIScore: it.AIScore,
			AIComment: it.AIComment, HumanComment: it.HumanComment, ReviewedBy: it.ReviewedBy,
			ReviewedAt: it.ReviewedAt, AIItems: toEvidenceViews(it.AIItems), HumanItems: toEvidenceViews(it.HumanItems),
		})
	}
	return v
}
