// Package domain is the DDD domain for the Interview bounded context.
//
// Layering rules (enforced by an architecture test):
//
//	domain/      entities, value objects, domain services, repository ports,
//	             domain events. No HTTP, SQL, messaging, LLM or framework imports.
//	application/ use cases; depends on domain ports only.
//	adapters/    repository/infra implementations; depend on domain ports.
//	transport/   HTTP/gRPC handlers; depend on application use cases.
package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anrror/Hiring/go/internal/platform/ddd"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
)

// SessionStatus is the lifecycle of an interview session.
type SessionStatus string

const (
	SessionCreated   SessionStatus = "created"
	SessionConsented SessionStatus = "consented"
	SessionInReview  SessionStatus = "in_review"
	SessionCompleted SessionStatus = "completed"
	SessionCancelled SessionStatus = "cancelled"
)

// ConsentState is the candidate's decision for this session.
type ConsentState string

const (
	ConsentNone      ConsentState = "none"
	ConsentGranted   ConsentState = "granted"
	ConsentDeclined  ConsentState = "declined"
	ConsentWithdrawn ConsentState = "withdrawn"
)

// ConsentScope is one purpose the candidate may authorise independently.
type ConsentScope string

const (
	ScopeRecording  ConsentScope = "recording"
	ScopeTranscribe ConsentScope = "transcribe"
	ScopeAIEval     ConsentScope = "ai_evaluate"
)

// Consent is a value object. A candidate may authorise each purpose
// independently; recording/transcription/AI evaluation must not be preselected
// by the system and must never be inferred from another scope.
type Consent struct {
	State       ConsentState
	Scopes      map[ConsentScope]bool
	At          time.Time
	TextVersion string
}

func NewConsent() Consent {
	return Consent{State: ConsentNone, Scopes: map[ConsentScope]bool{}}
}

func (c Consent) Allows(s ConsentScope) bool {
	return c.State == ConsentGranted && c.Scopes[s]
}

// Validate consents: only known scopes are accepted; "granted" requires at
// least one purpose and, per product policy, recording is mandatory for the AI
// workflow (a candidate can still refuse entirely and use manual mode).
func (c Consent) Validate() error {
	if c.State != ConsentGranted {
		return nil
	}
	if len(c.Scopes) == 0 {
		return errors.New("consent: at least one scope is required")
	}
	for s := range c.Scopes {
		switch s {
		case ScopeRecording, ScopeTranscribe, ScopeAIEval:
		default:
			return fmt.Errorf("consent: unknown scope %q", s)
		}
	}
	if !c.Scopes[ScopeRecording] {
		return errors.New("consent: recording scope is required to grant consent")
	}
	return nil
}

// CandidateRef identifies a candidate inside the owning tenant. It is a value
// object with the tenant embedded so an accidental cross-tenant reference is
// impossible to construct silently.
type CandidateRef struct {
	TenantID string
	ID       string
}

func (c CandidateRef) validate() error {
	if strings.TrimSpace(c.TenantID) == "" || strings.TrimSpace(c.ID) == "" {
		return errors.New("candidate ref: tenant and id are required")
	}
	return nil
}

// Domain errors.
var (
	ErrIllegalTransition  = errors.New("session: illegal transition")
	ErrConsentRequired    = errors.New("session: consent required")
	ErrConsentInvalid     = errors.New("session: invalid consent")
	ErrTerminal           = errors.New("session: terminal state")
	ErrObserverNotAllowed = errors.New("session: observer not permitted")
)

// Session is the aggregate root for an interview.
type Session struct {
	ddd.Aggregate
	id          string
	tenantID    string
	title       string
	jobID       string
	candidate   CandidateRef
	interviewer string
	status      SessionStatus
	rubricID    string
	consent     Consent
	observers   []string
	manualMode  bool
	// consentTokenHash is the SHA-256 hash of the active candidate consent-link
	// token; the raw token is shown once when generated and never stored. A
	// session without a token has no active link (expired or revoked).
	consentTokenHash      string
	consentTokenExpiresAt *time.Time
	createdAt             time.Time
	updatedAt             time.Time
}

// CreateSessionInput carries creation arguments. Now is injected for testability.
type CreateSessionInput struct {
	TenantID    string
	Title       string
	JobID       string
	Candidate   CandidateRef
	Interviewer string
	RubricID    string
	Now         time.Time
}

// NewSession validates invariants and returns a new aggregate in created state.
func NewSession(in CreateSessionInput) (*Session, error) {
	if strings.TrimSpace(in.TenantID) == "" {
		return nil, errors.New("session: tenant id is required")
	}
	if strings.TrimSpace(in.Interviewer) == "" {
		return nil, errors.New("session: interviewer id is required")
	}
	if err := in.Candidate.validate(); err != nil {
		return nil, err
	}
	if in.Candidate.TenantID != in.TenantID {
		return nil, errors.New("session: candidate belongs to another tenant")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = "Interview"
	}
	if utf8.RuneCountInString(title) > 200 {
		return nil, errors.New("session: title too long")
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	s := &Session{
		Aggregate:   ddd.NewAggregate(),
		id:          idgen.New("int"),
		tenantID:    in.TenantID,
		title:       title,
		jobID:       in.JobID,
		candidate:   in.Candidate,
		interviewer: in.Interviewer,
		status:      SessionCreated,
		rubricID:    in.RubricID,
		consent:     NewConsent(),
		createdAt:   now,
		updatedAt:   now,
	}
	s.Raise("interview.session_created", now, map[string]any{
		"session_id": s.id, "job_id": s.jobID, "candidate_id": s.candidate.ID, "rubric_id": s.rubricID,
	})
	return s, nil
}

func (s *Session) ID() string              { return s.id }
func (s *Session) TenantID() string        { return s.tenantID }
func (s *Session) Title() string           { return s.title }
func (s *Session) JobID() string           { return s.jobID }
func (s *Session) Candidate() CandidateRef { return s.candidate }
func (s *Session) Interviewer() string     { return s.interviewer }
func (s *Session) Status() SessionStatus   { return s.status }
func (s *Session) RubricID() string        { return s.rubricID }
func (s *Session) Consent() Consent        { return s.consent }
func (s *Session) Observers() []string {
	if s.observers == nil {
		return []string{}
	}
	return append([]string(nil), s.observers...)
}
func (s *Session) ManualMode() bool     { return s.manualMode }
func (s *Session) CreatedAt() time.Time { return s.createdAt }
func (s *Session) UpdatedAt() time.Time { return s.updatedAt }

// ConsentTokenHash returns the stored hash of the active consent-link token, or
// "" when no link is active.
func (s *Session) ConsentTokenHash() string { return s.consentTokenHash }

// ConsentTokenExpiresAt returns the expiry of the active consent-link token, or
// nil when no link is active.
func (s *Session) ConsentTokenExpiresAt() *time.Time {
	if s.consentTokenExpiresAt == nil {
		return nil
	}
	t := *s.consentTokenExpiresAt
	return &t
}

// SetConsentLink stores a new consent-link token hash and expiry. The previous
// link (if any) stops working immediately. Only a closed session is refused:
// re-sending a link while consent is already granted is allowed and simply
// replaces the token, matching the product's "re-send link" action.
func (s *Session) SetConsentLink(tokenHash string, expiresAt time.Time, now time.Time) error {
	if strings.TrimSpace(tokenHash) == "" {
		return errors.New("session: consent token hash is required")
	}
	if !expiresAt.After(now) {
		return errors.New("session: consent link expiry must be in the future")
	}
	if s.status == SessionCompleted || s.status == SessionCancelled {
		return ErrTerminal
	}
	s.consentTokenHash = tokenHash
	s.consentTokenExpiresAt = &expiresAt
	s.updatedAt = now
	s.Raise("interview.consent_link_rotated", now, map[string]any{"session_id": s.id, "expires_at": expiresAt.UTC().Format(time.RFC3339)})
	return nil
}

// GrantConsent records explicit per-purpose consent. Consents are only granted
// while the session is open; granting again replaces the previous decision and
// is audited as a new event.
func (s *Session) GrantConsent(scopes []ConsentScope, textVersion string, now time.Time) error {
	if s.isClosed() {
		return ErrTerminal
	}
	set := make(map[ConsentScope]bool, len(scopes))
	for _, sc := range scopes {
		set[sc] = true
	}
	c := Consent{State: ConsentGranted, Scopes: set, At: now, TextVersion: textVersion}
	if err := c.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrConsentInvalid, err)
	}
	s.consent = c
	s.updatedAt = now
	if s.status == SessionCreated {
		s.status = SessionConsented
	}
	s.Raise("interview.consent_granted", now, map[string]any{
		"session_id": s.id, "scopes": scopeStrings(set), "text_version": textVersion,
	})
	return nil
}

// DeclineConsent records a refusal. A declined session stays fully manual: no
// recording, transcription or AI evaluation may run.
func (s *Session) DeclineConsent(now time.Time) error {
	if s.isClosed() {
		return ErrTerminal
	}
	s.consent = Consent{State: ConsentDeclined, Scopes: map[ConsentScope]bool{}, At: now}
	s.manualMode = true
	s.updatedAt = now
	s.Raise("interview.consent_declined", now, map[string]any{"session_id": s.id})
	return nil
}

// WithdrawConsent allows the candidate to withdraw after granting. The session
// becomes manual-only; callers are responsible for cascading deletion of audio,
// transcripts and AI evidence through the Withdrawn event.
func (s *Session) WithdrawConsent(now time.Time) error {
	if s.consent.State != ConsentGranted {
		return errors.New("session: no granted consent to withdraw")
	}
	if s.status == SessionCompleted {
		return ErrTerminal
	}
	s.consent = Consent{State: ConsentWithdrawn, Scopes: map[ConsentScope]bool{}, At: now}
	s.manualMode = true
	s.updatedAt = now
	s.Raise("interview.consent_withdrawn", now, map[string]any{"session_id": s.id})
	return nil
}

// StartReview moves the session into human review. It requires either an
// explicit grant (with recording) or manual mode (declined/withdrawn); "none"
// consent cannot start AI-assisted review.
func (s *Session) StartReview(now time.Time) error {
	if s.status == SessionInReview {
		return nil
	}
	if s.status != SessionConsented && s.status != SessionCreated {
		return ErrIllegalTransition
	}
	if s.consent.State == ConsentNone && !s.manualMode {
		return ErrConsentRequired
	}
	if s.consent.State == ConsentGranted && !s.consent.Allows(ScopeRecording) {
		return ErrConsentRequired
	}
	s.status = SessionInReview
	s.updatedAt = now
	s.Raise("interview.review_started", now, map[string]any{"session_id": s.id, "manual_mode": s.manualMode})
	return nil
}

// Complete finalises the interview. Completed sessions reject further consent
// or observer changes but keep their evidence for audit.
func (s *Session) Complete(now time.Time) error {
	if s.status != SessionInReview && s.status != SessionConsented {
		if s.status == SessionCompleted {
			return nil
		}
		return ErrIllegalTransition
	}
	s.status = SessionCompleted
	s.updatedAt = now
	s.Raise("interview.session_completed", now, map[string]any{"session_id": s.id})
	return nil
}

// Cancel ends a session that did not complete. It is terminal.
func (s *Session) Cancel(now time.Time) error {
	if s.isClosed() {
		return ErrIllegalTransition
	}
	s.status = SessionCancelled
	s.updatedAt = now
	s.Raise("interview.session_cancelled", now, map[string]any{"session_id": s.id})
	return nil
}

// AddObserver grants one user read-only access to this session. Observers are
// per-session by design, never tenant-wide.
func (s *Session) AddObserver(userID string) error {
	if strings.TrimSpace(userID) == "" {
		return errors.New("session: observer user id is required")
	}
	if s.isClosed() {
		return ErrTerminal
	}
	for _, o := range s.observers {
		if o == userID {
			return nil
		}
	}
	s.observers = append(s.observers, userID)
	s.updatedAt = time.Now().UTC()
	s.Raise("interview.observer_added", s.updatedAt, map[string]any{"session_id": s.id, "user_id": userID})
	return nil
}

// RemoveObserver revokes one observer's per-session access and reports whether
// a grant existed. Removing a non-observer is a no-op (the caller decides
// whether that is a 404).
func (s *Session) RemoveObserver(userID string) bool {
	if s.isClosed() {
		return false
	}
	removed := false
	out := s.observers[:0]
	for _, o := range s.observers {
		if o != userID {
			out = append(out, o)
		} else {
			removed = true
		}
	}
	s.observers = out
	if removed {
		s.updatedAt = time.Now().UTC()
		s.Raise("interview.observer_removed", s.updatedAt, map[string]any{"session_id": s.id, "user_id": userID})
	}
	return removed
}

func (s *Session) isClosed() bool {
	return s.status == SessionCompleted || s.status == SessionCancelled
}

// Rehydrate rebuilds an aggregate from persistence without re-validating or
// emitting events. Event version is restored so optimistic locking keeps
// working across load/save cycles.
func Rehydrate(in RehydrateInput) *Session {
	s := &Session{
		Aggregate:   ddd.NewAggregate(),
		id:          in.ID,
		tenantID:    in.TenantID,
		title:       in.Title,
		jobID:       in.JobID,
		candidate:   in.Candidate,
		interviewer: in.Interviewer,
		status:      in.Status,
		rubricID:    in.RubricID,
		consent:     in.Consent,
		observers:   append([]string(nil), in.Observers...),
		manualMode:  in.ManualMode,
		createdAt:   in.CreatedAt,
		updatedAt:   in.UpdatedAt,
	}
	if in.ConsentTokenHash != "" {
		s.consentTokenHash = in.ConsentTokenHash
	}
	if in.ConsentTokenExpiresAt != nil {
		t := *in.ConsentTokenExpiresAt
		s.consentTokenExpiresAt = &t
	}
	if in.Consent.Scopes == nil {
		s.consent.Scopes = map[ConsentScope]bool{}
	}
	s.Restore(in.Version)
	return s
}

type RehydrateInput struct {
	ID                    string
	TenantID              string
	Title                 string
	JobID                 string
	Candidate             CandidateRef
	Interviewer           string
	Status                SessionStatus
	RubricID              string
	Consent               Consent
	Observers             []string
	ManualMode            bool
	ConsentTokenHash      string
	ConsentTokenExpiresAt *time.Time
	Version               int
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

func scopeStrings(set map[ConsentScope]bool) []string {
	out := make([]string, 0, len(set))
	for sc := range set {
		out = append(out, string(sc))
	}
	return out
}
