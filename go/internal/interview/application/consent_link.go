package application

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	domain "github.com/anrror/Hiring/go/internal/interview/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

// Candidate consent links.
//
// Consent must be the candidate's own act. A session carries a high-entropy
// consent-link token; only its SHA-256 hash is stored. The candidate opens the
// link (no account) and grants, refuses or withdraws consent. The token lookup
// is a narrow read (PostgreSQL policy consent_link_lookup keyed by the token
// hash, migration 0025), then the decision is applied inside the session's own
// tenant transaction with a synthetic candidate principal so the audit chain
// attributes the decision to the candidate, not to a recruiter.

const (
	defaultConsentTTL       = 7 * 24 * time.Hour
	defaultConsentTextVer   = "v1"
	consentLinkTokenPrefix  = "ios_cns"
	consentLinkTokenEntropy = 24
)

// ConsentLinkView is returned when a link is issued or rotated. The raw token
// is shown exactly once; only its hash is stored.
type ConsentLinkView struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// PublicConsentView is the candidate-facing view of a consent link. It exposes
// the session title/status and the consent state but no internal identifiers
// and no other candidate data.
type PublicConsentView struct {
	SessionID      string      `json:"session_id"`
	SessionTitle   string      `json:"session_title"`
	SessionStatus  string      `json:"session_status"`
	Consent        ConsentView `json:"consent"`
	TextVersion    string      `json:"text_version"`
	ExpiresAt      *time.Time  `json:"expires_at,omitempty"`
	Scopes         []string    `json:"scopes"`
	ConsentExpired bool        `json:"consent_expired"`
}

func newConsentToken() (string, string, error) {
	buf := make([]byte, consentLinkTokenEntropy)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	raw := consentLinkTokenPrefix + "_" + hex.EncodeToString(buf)
	sum := sha256.Sum256([]byte(raw))
	return raw, hex.EncodeToString(sum[:]), nil
}

func hashConsentToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// WithConsentPolicy configures the consent-link TTL and the consent text
// version recorded on decisions. Defaults: 7 days, "v1".
func (s *Service) WithConsentPolicy(ttl time.Duration, textVersion string) *Service {
	if ttl > 0 {
		s.consentTTL = ttl
	}
	if strings.TrimSpace(textVersion) != "" {
		s.consentTextVersion = textVersion
	}
	return s
}

// candidateContext attaches a synthetic candidate principal and the tenant so
// events raised by the decision are attributed to the candidate. It never
// satisfies auth.Guard (candidates cannot exercise tenant use cases).
func candidateContext(ctx context.Context, tenantID, candidateID string) context.Context {
	ctx = tenant.With(ctx, tenant.ID(tenantID))
	return auth.With(ctx, auth.Principal{UserID: candidateID, Role: auth.RoleObserver, Candidate: true})
}

// IssueConsentLink creates (or rotates) the session's candidate consent link.
// The previous link stops working immediately. Recruiters and admins may issue
// a link for any session; an interviewer only for a session they conduct.
func (s *Service) IssueConsentLink(ctx context.Context, sessionID string) (*ConsentLinkView, error) {
	p, tid, err := auth.Guard(ctx)
	if err != nil {
		return nil, err
	}
	sess, err := s.repo.FindByID(ctx, string(tid), sessionID)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if !s.canEditSession(p, sess) {
		return nil, apperr.Forbidden("this role cannot manage the consent link of this interview")
	}
	raw, hash, err := newConsentToken()
	if err != nil {
		return nil, apperr.Internal(err)
	}
	now := s.clock.Now()
	expires := now.Add(s.consentTTL)
	if err := sess.SetConsentLink(hash, expires, now); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.repo.Save(ctx, string(tid), sess); err != nil {
		return nil, mapRepoErr(err)
	}
	if err := s.publish(ctx, sess); err != nil {
		return nil, err
	}
	return &ConsentLinkView{Token: raw, ExpiresAt: expires}, nil
}

// canEditSession mirrors CanWriteSession without re-reading the session:
// admins and recruiters may edit the whole tenant, an interviewer only the
// session they conduct. Observers and auditors never edit.
func (s *Service) canEditSession(p auth.Principal, sess *domain.Session) bool {
	return p.Role == auth.RoleAdmin || p.Role == auth.RoleRecruiter ||
		(p.Role == auth.RoleInterviewer && sess.Interviewer() == p.UserID)
}

// ResolveConsentToken resolves a raw consent token to the owning tenant and
// session. It runs before any tenant transaction and exposes only the row
// matching the token hash. Unknown tokens are reported as not found; the caller
// must not reveal whether a token existed but expired.
func (s *Service) ResolveConsentToken(ctx context.Context, raw string) (tenantID, sessionID string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", apperr.NotFound("consent link not found")
	}
	tid, sid, err := s.repo.FindByConsentTokenHash(ctx, hashConsentToken(raw))
	if err != nil {
		if isRepoNotFound(err) {
			return "", "", apperr.NotFound("consent link not found")
		}
		return "", "", apperr.Internal(err)
	}
	if tid == "" || sid == "" {
		return "", "", apperr.NotFound("consent link not found")
	}
	return tid, sid, nil
}

// PublicConsent returns the candidate-facing view for a consent link. An
// expired link is 410 CONSENT_EXPIRED (the view is not returned; the message
// tells the candidate to ask for a resend).
func (s *Service) PublicConsent(ctx context.Context, raw string) (*PublicConsentView, error) {
	tid, sid, err := s.ResolveConsentToken(ctx, raw)
	if err != nil {
		return nil, err
	}
	sess, err := s.repo.FindByID(ctx, tid, sid)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if sess.ConsentTokenHash() == "" || hashConsentToken(raw) != sess.ConsentTokenHash() {
		return nil, apperr.NotFound("consent link not found")
	}
	if exp := sess.ConsentTokenExpiresAt(); exp == nil || !exp.After(s.clock.Now()) {
		return nil, apperr.New("CONSENT_EXPIRED", "the consent link has expired; ask the interviewer to resend it", 410)
	}
	return s.publicConsentView(sess)
}

// ResolveConsentLinkWithTenant resolves the public consent token to its tenant
// and session without any tenant session. Transport uses it to open the
// tenant's UnitOfWork before calling ApplyPublicConsent.
func (s *Service) ResolveConsentLinkWithTenant(ctx context.Context, raw string) (string, string, error) {
	return s.ResolveConsentToken(ctx, raw)
}

// ApplyPublicConsent records the candidate's decision from the public link:
// grant (at least recording, plus optional transcribe/ai_evaluate), refuse
// (manual-only session) or withdraw (purge derived data via the event cascade).
//
// The caller has already resolved the token to (tenantID, sessionID) before
// opening the tenant transaction: inside a tenant transaction the narrow
// token lookup policy (which only applies with no tenant set) is no longer
// active, so the resolution must not be repeated here.
func (s *Service) ApplyPublicConsent(ctx context.Context, tenantID, sessionID, raw, decision string, scopes []string) (*PublicConsentView, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(raw) == "" {
		return nil, apperr.NotFound("consent link not found")
	}
	sess, err := s.repo.FindByID(ctx, tenantID, sessionID)
	if err != nil {
		return nil, mapRepoErr(err)
	}
	if sess.ConsentTokenHash() == "" || hashConsentToken(raw) != sess.ConsentTokenHash() {
		return nil, apperr.NotFound("consent link not found")
	}
	if exp := sess.ConsentTokenExpiresAt(); exp == nil || !exp.After(s.clock.Now()) {
		return nil, apperr.New("CONSENT_EXPIRED", "the consent link has expired; ask the interviewer to resend it", 410)
	}
	decision = strings.ToLower(strings.TrimSpace(decision))
	now := s.clock.Now()
	cctx := candidateContext(ctx, tenantID, sess.Candidate().ID)
	switch decision {
	case "grant":
		if sess.Consent().State == domain.ConsentGranted {
			return nil, apperr.ConflictCode("CONSENT_ALREADY_GRANTED", "consent has already been recorded; withdraw first to change the scope")
		}
		parsed, err := parseConsentScopes(scopes)
		if err != nil {
			return nil, err
		}
		if err := sess.GrantConsent(parsed, s.consentTextVersion, now); err != nil {
			return nil, mapDomainErr(err)
		}
	case "refuse":
		if sess.Status() == domain.SessionCompleted || sess.Status() == domain.SessionCancelled {
			return nil, apperr.Conflict("session is closed")
		}
		if err := sess.DeclineConsent(now); err != nil {
			return nil, mapDomainErr(err)
		}
	case "withdraw":
		if err := sess.WithdrawConsent(now); err != nil {
			return nil, apperr.Conflict("there is no granted consent to withdraw")
		}
	default:
		return nil, apperr.Invalid("decision must be grant, refuse or withdraw")
	}
	if err := s.repo.Save(ctx, tenantID, sess); err != nil {
		return nil, mapRepoErr(err)
	}
	if err := s.publish(cctx, sess); err != nil {
		return nil, err
	}
	return s.publicConsentView(sess)
}

// tokenIsLive reports whether the session's stored token hash matches the raw
// token supplied and the link has not expired. It does not reveal which check
// failed to the caller.
func tokenIsLive(sess *domain.Session, raw string, now time.Time) bool {
	if sess.ConsentTokenHash() == "" || hashConsentToken(raw) != sess.ConsentTokenHash() {
		return false
	}
	exp := sess.ConsentTokenExpiresAt()
	return exp != nil && exp.After(now)
}

// parseConsentScopes validates the candidate's chosen purposes. Recording is
// required: transcription and AI evaluation cannot be authorised on their own.
func parseConsentScopes(scopes []string) ([]domain.ConsentScope, error) {
	seen := map[domain.ConsentScope]bool{}
	out := make([]domain.ConsentScope, 0, len(scopes))
	for _, sc := range scopes {
		s := domain.ConsentScope(strings.TrimSpace(sc))
		switch s {
		case domain.ScopeRecording, domain.ScopeTranscribe, domain.ScopeAIEval:
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		case "":
			// ignore blanks
		default:
			return nil, apperr.Invalid("unknown consent scope: " + string(s))
		}
	}
	if len(out) == 0 {
		return nil, apperr.Invalid("at least one consent scope is required")
	}
	if !seen[domain.ScopeRecording] {
		return nil, apperr.Invalid("recording is required to grant transcription or AI evaluation")
	}
	return out, nil
}

func (s *Service) publicConsentView(sess *domain.Session) (*PublicConsentView, error) {
	c := sess.Consent()
	scopes := make([]string, 0, len(c.Scopes))
	for sc, allowed := range c.Scopes {
		if allowed {
			scopes = append(scopes, string(sc))
		}
	}
	sortStrings(scopes)
	exp := sess.ConsentTokenExpiresAt()
	expired := exp == nil || !exp.After(s.clock.Now())
	return &PublicConsentView{
		SessionID: sess.ID(), SessionTitle: sess.Title(), SessionStatus: string(sess.Status()),
		Consent:     ConsentView{State: string(c.State), Scopes: scopes, TextVersion: c.TextVersion},
		TextVersion: s.consentTextVersion, ExpiresAt: exp, Scopes: scopes, ConsentExpired: expired,
	}, nil
}

func sortStrings(in []string) {
	for i := 1; i < len(in); i++ {
		for j := i; j > 0 && in[j] < in[j-1]; j-- {
			in[j], in[j-1] = in[j-1], in[j]
		}
	}
}

func isRepoNotFound(err error) bool {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae.Code == "NOT_FOUND"
	}
	return errors.Is(err, domain.ErrNotFound)
}
