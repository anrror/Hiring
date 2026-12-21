// Package application holds interview use cases. It depends on domain ports and
// platform services; it does not import HTTP, SQL, Kafka or any LLM client.
package application

import (
	"context"
	"errors"
	"sort"
	"time"

	domain "github.com/anrror/Hiring/go/internal/interview/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
)

// Service exposes the interview use cases.
type Service struct {
	repo        domain.SessionRepository
	transcripts domain.TranscriptRepository
	rubrics     domain.RubricRepository
	bus         events.Bus
	clock       clock.Clock
	// consentTTL is the lifetime of a candidate consent link and
	// consentTextVersion is recorded on decisions. Defaults: 7 days, "v1".
	consentTTL         time.Duration
	consentTextVersion string
}

type Options struct {
	Repo        domain.SessionRepository
	Transcripts domain.TranscriptRepository
	Rubrics     domain.RubricRepository
	Bus         events.Bus
	Clock       clock.Clock
}

func NewService(opts Options) *Service {
	clk := opts.Clock
	if clk == nil {
		clk = clock.System{}
	}
	return &Service{repo: opts.Repo, transcripts: opts.Transcripts, rubrics: opts.Rubrics, bus: opts.Bus, clock: clk,
		consentTTL: defaultConsentTTL, consentTextVersion: defaultConsentTextVer}
}

// AddTranscript stores a new transcript version for a session. A transcript is
// derived from candidate speech, so the session must currently allow the
// transcribe purpose; the caller supplies no version number and can never
// overwrite an earlier transcript (each run adds a new version and evidence
// quotes already verified against an older version stay valid).
func (s *Service) AddTranscript(ctx context.Context, sessionID, provider string, segments []domain.TranscriptSegment) (*TranscriptView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	if s.transcripts == nil {
		return nil, apperr.Unavailable("TRANSCRIPT_STORE_NOT_CONFIGURED", "transcript storage is not configured")
	}
	sess, err := s.repo.FindByID(ctx, string(tid), sessionID)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if !sess.Consent().Allows(domain.ScopeTranscribe) {
		return nil, apperr.Forbidden("candidate consent for transcription is not granted")
	}
	number, err := s.transcripts.NextNumber(ctx, string(tid), sessionID)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	tr, err := domain.NewTranscript(string(tid), sessionID, provider, number, segments, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := s.transcripts.Save(ctx, string(tid), tr); err != nil {
		return nil, mapRepoErr(err)
	}
	if err := s.publishTranscript(ctx, tr); err != nil {
		return nil, err
	}
	return toTranscriptView(tr), nil
}

// LatestTranscript returns the newest transcript of a session to members who
// can see the session (auditors never read interview content; observers see
// only sessions they were explicitly added to). Evidence uses it through a
// narrow reader port to verify quotes; the raw text never appears in an event
// or audit record.
func (s *Service) LatestTranscript(ctx context.Context, sessionID string) (*TranscriptView, error) {
	p, tid, err := auth.Guard(ctx)
	if err != nil {
		return nil, err
	}
	if s.transcripts == nil {
		return nil, apperr.Unavailable("TRANSCRIPT_STORE_NOT_CONFIGURED", "transcript storage is not configured")
	}
	sess, err := s.repo.FindByID(ctx, string(tid), sessionID)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if !canSeeSession(p, sess) {
		return nil, apperr.Forbidden("this role cannot read interview content")
	}
	tr, err := s.transcripts.LatestBySession(ctx, string(tid), sessionID)
	if err != nil {
		return nil, mapTranscriptErr(err)
	}
	return toTranscriptView(tr), nil
}

// PurgeTranscripts deletes every transcript version of a session. It is a
// system reaction to consent withdrawal (not a user-facing use case): candidate
// speech must not survive withdrawn consent. The audit chain is append-only and
// keeps the withdrawal record plus the transcript-added metadata, never the text.
func (s *Service) PurgeTranscripts(ctx context.Context, tenantID, sessionID string) (int, error) {
	if tenantID == "" || sessionID == "" {
		return 0, apperr.Invalid("tenant and session are required")
	}
	if s.transcripts == nil {
		return 0, nil
	}
	return s.transcripts.DeleteBySession(ctx, tenantID, sessionID)
}

func (s *Service) publishTranscript(ctx context.Context, tr *domain.Transcript) error {
	if s.bus == nil {
		tr.ClearEvents()
		return nil
	}
	for _, ev := range tr.Events() {
		env := events.Envelope{
			TenantID: tr.TenantID(), Name: ev.Name, OccurredAt: ev.OccurredAt, Payload: ev.Payload,
			Metadata: mergeEventMetadata(ctx, ev.Metadata),
		}
		if err := s.bus.Publish(ctx, env); err != nil {
			return apperr.Internal(err)
		}
	}
	tr.ClearEvents()
	return nil
}

func mapTranscriptErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrTranscriptNotFound):
		return apperr.NotFound("transcript not found")
	case errors.Is(err, domain.ErrTranscriptInvalid):
		return apperr.Invalid(err.Error())
	case errors.Is(err, domain.ErrVersionConflict):
		return apperr.Conflict("transcript was modified concurrently")
	default:
		return apperr.Internal(err)
	}
}

// TranscriptView is the API representation. The text is included only in the
// transcript endpoints themselves and never in audit or event payloads.
type TranscriptView struct {
	ID        string                     `json:"id"`
	SessionID string                     `json:"session_id"`
	Version   int                        `json:"version"`
	Provider  string                     `json:"provider"`
	Status    string                     `json:"status"`
	Text      string                     `json:"text"`
	Segments  []domain.TranscriptSegment `json:"segments"`
}

func toTranscriptView(t *domain.Transcript) *TranscriptView {
	return &TranscriptView{
		ID: t.ID(), SessionID: t.SessionID(), Version: t.Number(), Provider: t.Provider(),
		Status: string(t.Status()), Text: t.Text(), Segments: t.Segments(),
	}
}

// CreateSession creates an interview for a candidate. Tenant and actor come
// from the authenticated context; only tenant admins and recruiters may start
// interviews.
func (s *Service) CreateSession(ctx context.Context, req CreateSessionRequest) (*SessionView, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	if req.CandidateID == "" {
		return nil, apperr.Invalid("candidate_id is required")
	}
	now := s.clock.Now()
	sess, err := domain.NewSession(domain.CreateSessionInput{
		TenantID:    string(tid),
		Title:       req.Title,
		JobID:       req.JobID,
		Candidate:   domain.CandidateRef{TenantID: string(tid), ID: req.CandidateID},
		Interviewer: firstNonEmpty(req.InterviewerID, p.UserID),
		RubricID:    req.RubricID,
		Now:         now,
	})
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := s.repo.Save(ctx, string(tid), sess); err != nil {
		return nil, mapRepoErr(err)
	}
	if err := s.publish(ctx, sess); err != nil {
		return nil, err
	}
	return toView(sess), nil
}

// canSeeSession applies the per-role content visibility rule of the interview
// context. Auditors never read interview content; observers see only sessions
// they were explicitly added to; interviewers see sessions they conduct; admins
// and recruiters see the whole tenant.
func canSeeSession(p auth.Principal, sess *domain.Session) bool {
	switch p.Role {
	case auth.RoleAuditor:
		return false
	case auth.RoleObserver:
		for _, o := range sess.Observers() {
			if o == p.UserID {
				return true
			}
		}
		return false
	case auth.RoleInterviewer:
		return sess.Interviewer() == p.UserID
	case auth.RoleAdmin, auth.RoleRecruiter:
		return true
	default:
		return false
	}
}

// CanReadSession reports whether the caller may read the content of one
// session. Other bounded contexts (Evidence) use it through a narrow port so
// they enforce the same visibility rule as the interview list and transcript
// endpoints: auditors never read interview content, observers only sessions
// they were granted, interviewers only sessions they conduct, admins and
// recruiters the whole tenant.
func (s *Service) CanReadSession(ctx context.Context, sessionID string) error {
	p, tid, err := auth.Guard(ctx)
	if err != nil {
		return err
	}
	sess, err := s.repo.FindByID(ctx, string(tid), sessionID)
	if err != nil {
		return mapRepoErr(err)
	}
	if !canSeeSession(p, sess) {
		return apperr.Forbidden("this role cannot read this interview")
	}
	return nil
}

// CanWriteSession reports whether the caller may modify the human review of a
// session: admins and recruiters may for the whole tenant, an interviewer only
// for the session they conduct. Observers and auditors never write.
func (s *Service) CanWriteSession(ctx context.Context, sessionID string) error {
	p, tid, err := auth.Guard(ctx)
	if err != nil {
		return err
	}
	sess, err := s.repo.FindByID(ctx, string(tid), sessionID)
	if err != nil {
		return mapRepoErr(err)
	}
	allowed := p.Role == auth.RoleAdmin || p.Role == auth.RoleRecruiter ||
		(p.Role == auth.RoleInterviewer && sess.Interviewer() == p.UserID)
	if !allowed {
		return apperr.Forbidden("this role cannot modify the review of this interview")
	}
	return nil
}

// ListSessions returns sessions in the caller's tenant, filtered by the
// caller's role visibility. The tenant is derived from context; the API has no
// tenant parameter to tamper with.
func (s *Service) ListSessions(ctx context.Context, limit int) ([]SessionView, error) {
	p, tid, err := auth.Guard(ctx)
	if err != nil {
		return nil, err
	}
	if p.Role == auth.RoleAuditor {
		return []SessionView{}, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.repo.List(ctx, string(tid), limit)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	out := make([]SessionView, 0, len(rows))
	for _, row := range rows {
		if !canSeeSession(p, row) {
			continue
		}
		out = append(out, *toView(row))
	}
	return out, nil
}

// ConsentFor returns the current consent decision for a session in the caller's
// tenant. Other bounded contexts use it through their own narrow ports to
// enforce purpose-specific gates (for example AI evaluation requires the
// ai_evaluate purpose). It never exposes candidate content.
func (s *Service) ConsentFor(ctx context.Context, sessionID string) (ConsentView, error) {
	_, tid, err := auth.Guard(ctx)
	if err != nil {
		return ConsentView{}, err
	}
	sess, err := s.repo.FindByID(ctx, string(tid), sessionID)
	if err != nil {
		return ConsentView{}, mapRepoErr(err)
	}
	c := sess.Consent()
	scopes := make([]string, 0, len(c.Scopes))
	for sc, allowed := range c.Scopes {
		if allowed {
			scopes = append(scopes, string(sc))
		}
	}
	sort.Strings(scopes)
	return ConsentView{State: string(c.State), Scopes: scopes, TextVersion: c.TextVersion}, nil
}

// GrantConsent records the candidate's per-purpose consent. Recruiters can
// record it when operating the consent link; observers cannot.
func (s *Service) GrantConsent(ctx context.Context, sessionID string, scopes []string, textVersion string) (*SessionView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	sess, err := s.repo.FindByID(ctx, string(tid), sessionID)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	parsed := make([]domain.ConsentScope, 0, len(scopes))
	for _, sc := range scopes {
		parsed = append(parsed, domain.ConsentScope(sc))
	}
	now := s.clock.Now()
	if err := sess.GrantConsent(parsed, textVersion, now); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.repo.Save(ctx, string(tid), sess); err != nil {
		return nil, mapRepoErr(err)
	}
	if err := s.publish(ctx, sess); err != nil {
		return nil, err
	}
	return toView(sess), nil
}

// WithdrawConsent removes consent and signals listeners to delete derived data.
func (s *Service) WithdrawConsent(ctx context.Context, sessionID string) (*SessionView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	sess, err := s.repo.FindByID(ctx, string(tid), sessionID)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if err := sess.WithdrawConsent(s.clock.Now()); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.repo.Save(ctx, string(tid), sess); err != nil {
		return nil, mapRepoErr(err)
	}
	if err := s.publish(ctx, sess); err != nil {
		return nil, err
	}
	return toView(sess), nil
}

// AddObserver grants per-session observer access. Observers are scoped to one
// session and never tenant-wide.
func (s *Service) AddObserver(ctx context.Context, sessionID, userID string) (*SessionView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	if userID == "" {
		return nil, apperr.Invalid("user_id is required")
	}
	sess, err := s.repo.FindByID(ctx, string(tid), sessionID)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if err := sess.AddObserver(userID); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.repo.Save(ctx, string(tid), sess); err != nil {
		return nil, mapRepoErr(err)
	}
	if err := s.publish(ctx, sess); err != nil {
		return nil, err
	}
	return toView(sess), nil
}

// RemoveObserver revokes an observer's per-session access. It mirrors
// AddObserver: only admins and recruiters may revoke, and revoking a grant that
// does not exist is reported as not found.
func (s *Service) RemoveObserver(ctx context.Context, sessionID, userID string) (*SessionView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	if userID == "" {
		return nil, apperr.Invalid("user_id is required")
	}
	sess, err := s.repo.FindByID(ctx, string(tid), sessionID)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if !sess.RemoveObserver(userID) {
		return nil, apperr.NotFound("observer grant not found")
	}
	if err := s.repo.Save(ctx, string(tid), sess); err != nil {
		return nil, mapRepoErr(err)
	}
	if err := s.publish(ctx, sess); err != nil {
		return nil, err
	}
	return toView(sess), nil
}

// DeclineConsent records the candidate's refusal: the session becomes
// manual-only and can still be reviewed by a human without any AI purpose.
func (s *Service) DeclineConsent(ctx context.Context, sessionID string) (*SessionView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	sess, err := s.repo.FindByID(ctx, string(tid), sessionID)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if err := sess.DeclineConsent(s.clock.Now()); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.repo.Save(ctx, string(tid), sess); err != nil {
		return nil, mapRepoErr(err)
	}
	if err := s.publish(ctx, sess); err != nil {
		return nil, err
	}
	return toView(sess), nil
}

// StartReview moves a session into human review. It requires either granted
// consent with recording or manual mode (declined/withdrawn).
func (s *Service) StartReview(ctx context.Context, sessionID string) (*SessionView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	sess, err := s.repo.FindByID(ctx, string(tid), sessionID)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if err := sess.StartReview(s.clock.Now()); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.repo.Save(ctx, string(tid), sess); err != nil {
		return nil, mapRepoErr(err)
	}
	if err := s.publish(ctx, sess); err != nil {
		return nil, err
	}
	return toView(sess), nil
}

// Complete finalises an interview session. Completed sessions reject further
// consent or observer changes; their evidence and audit history remain.
func (s *Service) Complete(ctx context.Context, sessionID string) (*SessionView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	sess, err := s.repo.FindByID(ctx, string(tid), sessionID)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if err := sess.Complete(s.clock.Now()); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.repo.Save(ctx, string(tid), sess); err != nil {
		return nil, mapRepoErr(err)
	}
	if err := s.publish(ctx, sess); err != nil {
		return nil, err
	}
	return toView(sess), nil
}

// Cancel ends a session that will not complete. It is terminal.
func (s *Service) Cancel(ctx context.Context, sessionID string) (*SessionView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	sess, err := s.repo.FindByID(ctx, string(tid), sessionID)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if err := sess.Cancel(s.clock.Now()); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.repo.Save(ctx, string(tid), sess); err != nil {
		return nil, mapRepoErr(err)
	}
	if err := s.publish(ctx, sess); err != nil {
		return nil, err
	}
	return toView(sess), nil
}

func (s *Service) publish(ctx context.Context, sess *domain.Session) error {
	if s.bus == nil {
		sess.ClearEvents()
		return nil
	}
	for _, ev := range sess.Events() {
		env := events.Envelope{
			TenantID:   sess.TenantID(),
			Name:       ev.Name,
			OccurredAt: ev.OccurredAt,
			Payload:    ev.Payload,
			Metadata:   mergeEventMetadata(ctx, ev.Metadata),
		}
		if err := s.bus.Publish(ctx, env); err != nil {
			return apperr.Internal(err)
		}
	}
	sess.ClearEvents()
	return nil
}

// mergeEventMetadata attributes the event to the acting principal.
func mergeEventMetadata(ctx context.Context, eventMeta map[string]string) map[string]string {
	meta := map[string]string{}
	for k, v := range eventMeta {
		meta[k] = v
	}
	for k, v := range auth.EventMetadata(ctx) {
		meta[k] = v
	}
	if len(meta) == 0 {
		return nil
	}
	return meta
}

func mapRepoErr(err error) error {
	if errors.Is(err, domain.ErrNotFound) {
		return apperr.NotFound("session not found")
	}
	if errors.Is(err, domain.ErrVersionConflict) {
		return apperr.Conflict("session was modified concurrently; retry")
	}
	return apperr.Internal(err)
}

func mapDomainErr(err error) error {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae
	}
	switch {
	case errors.Is(err, domain.ErrConsentRequired):
		return apperr.Conflict("candidate consent is required")
	case errors.Is(err, domain.ErrConsentInvalid):
		return apperr.Invalid(err.Error())
	case errors.Is(err, domain.ErrIllegalTransition), errors.Is(err, domain.ErrTerminal):
		return apperr.Conflict(err.Error())
	case errors.Is(err, domain.ErrObserverNotAllowed):
		return apperr.Forbidden(err.Error())
	default:
		return apperr.Invalid(err.Error())
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

type CreateSessionRequest struct {
	JobID         string `json:"job_id"`
	Title         string `json:"title"`
	CandidateID   string `json:"candidate_id"`
	InterviewerID string `json:"interviewer_id"`
	RubricID      string `json:"rubric_id"`
}

// SessionView is a read model for transport; it omits internal fields and never
// echoes auth material.
type SessionView struct {
	ID          string      `json:"id"`
	Title       string      `json:"title"`
	JobID       string      `json:"job_id"`
	CandidateID string      `json:"candidate_id"`
	Interviewer string      `json:"interviewer"`
	Status      string      `json:"status"`
	RubricID    string      `json:"rubric_id"`
	Consent     ConsentView `json:"consent"`
	ManualMode  bool        `json:"manual_mode"`
	Observers   []string    `json:"observers"`
}

type ConsentView struct {
	State       string   `json:"state"`
	Scopes      []string `json:"scopes"`
	TextVersion string   `json:"text_version"`
}

func toView(s *domain.Session) *SessionView {
	c := s.Consent()
	scopes := make([]string, 0, len(c.Scopes))
	for sc, allowed := range c.Scopes {
		if allowed {
			scopes = append(scopes, string(sc))
		}
	}
	observers := s.Observers()
	if observers == nil {
		observers = []string{}
	}
	return &SessionView{
		ID:          s.ID(),
		Title:       s.Title(),
		JobID:       s.JobID(),
		CandidateID: s.Candidate().ID,
		Interviewer: s.Interviewer(),
		Status:      string(s.Status()),
		RubricID:    s.RubricID(),
		Consent:     ConsentView{State: string(c.State), Scopes: scopes, TextVersion: c.TextVersion},
		ManualMode:  s.ManualMode(),
		Observers:   observers,
	}
}
