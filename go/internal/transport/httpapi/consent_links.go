package httpapi

import (
	"context"
	"net/http"
	"strings"

	interviewapp "github.com/anrror/Hiring/go/internal/interview/application"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
)

// Candidate consent-link HTTP surface.
//
//   POST /api/interviews/{id}/consent-link   (authenticated: admin/recruiter/
//        interviewer-for-own-session) — issue or rotate the link; returns the
//        raw token exactly once.
//   GET  /api/public/consent/{token}         (unauthenticated) — candidate view.
//   POST /api/public/consent/{token}         (unauthenticated) — candidate
//        decision: grant (scopes), refuse, withdraw.
//
// The public routes never consult a session cookie: a consent decision must be
// the candidate's own act. The token is resolved outside any tenant
// transaction; the decision itself runs in the session's tenant transaction
// when the UnitOfWork is configured.

func (s *Server) handleConsentLinkAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/interviews/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] != "consent-link" {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	v, err := s.sys.Interview.IssueConsentLink(r.Context(), parts[0])
	if err != nil {
		writeError(w, err)
		return
	}
	resp := map[string]any{"token": v.Token, "expires_at": v.ExpiresAt}
	if s.publicBaseURL != "" {
		resp["candidate_link"] = strings.TrimRight(s.publicBaseURL, "/") + "/consent/" + v.Token
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handlePublicConsent(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimPrefix(r.URL.Path, "/api/public/consent/")
	raw = strings.Trim(raw, "/")
	if raw == "" || strings.Contains(raw, "/") {
		writeError(w, apperr.NotFound("consent link not found"))
		return
	}
	switch r.Method {
	case http.MethodGet:
		view, err := s.sys.Interview.PublicConsent(r.Context(), raw)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	case http.MethodPost:
		var body struct {
			Decision string   `json:"decision"`
			Scopes   []string `json:"scopes"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		// Resolve the token to its tenant first so the decision can run inside
		// that tenant's transaction (candidate lookup + session write + outbox).
		tenantID, sessionID, err := s.sys.Interview.ResolveConsentLinkWithTenant(r.Context(), raw)
		if err != nil {
			writeError(w, err)
			return
		}
		apply := func(ctx context.Context) (*interviewapp.PublicConsentView, error) {
			return s.sys.Interview.ApplyPublicConsent(ctx, tenantID, sessionID, raw, body.Decision, body.Scopes)
		}
		if s.runInTx == nil {
			view, err := apply(r.Context())
			if err != nil {
				writeError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, view)
			return
		}
		var view *interviewapp.PublicConsentView
		txErr := s.runInTx(r.Context(), tenantID, func(txCtx context.Context) error {
			var applyErr error
			view, applyErr = apply(txCtx)
			return applyErr
		})
		if txErr != nil {
			writeError(w, txErr)
			return
		}
		writeJSON(w, http.StatusOK, view)
	default:
		writeError(w, apperr.Invalid("method not allowed"))
	}
}
