package httpapi

import (
	"net/http"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
)

// ---- multi-factor authentication (self-service) ----
//
// Any authenticated human user may manage their own MFA. The enrollment is a
// two-step flow: POST /api/auth/mfa/begin returns a fresh secret (shown once),
// POST /api/auth/mfa/confirm verifies a code before the secret becomes active.
// API keys and platform-admin sessions cannot manage tenant-user MFA.

func (s *Server) handleMFA(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		v, err := s.ident.MFAStatus(r.Context())
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
	case http.MethodPost:
		writeError(w, apperr.Invalid("method not allowed"))
	default:
		writeError(w, apperr.Invalid("method not allowed"))
	}
}

func (s *Server) handleMFAAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	switch r.URL.Path {
	case "/api/auth/mfa/begin":
		v, err := s.ident.BeginMFAEnrollment(r.Context())
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
	case "/api/auth/mfa/confirm":
		var body struct {
			Code string `json:"code"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		v, err := s.ident.ConfirmMFAEnrollment(r.Context(), body.Code)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
	case "/api/auth/mfa/disable":
		v, err := s.ident.DisableMFA(r.Context())
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
	default:
		writeError(w, apperr.NotFound("route not found"))
	}
}
