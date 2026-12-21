package httpapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
	recruitingapp "github.com/anrror/Hiring/go/internal/recruiting/application"
)

// Public careers HTTP surface. These routes are unauthenticated by design:
// the candidate names the tenant (slug or id) and the job in the URL, and the
// application is gated by the privacy notice consent. No cookie/bearer is
// consulted; a present session is ignored so a public submission is always
// attributed to the candidate, not to whoever is logged in.
//
// Routes:
//   GET  /api/public/careers/{tenant}
//   GET  /api/public/careers/{tenant}/jobs/{job}
//   POST /api/public/careers/{tenant}/jobs/{job}/apply

func (s *Server) handlePublicCareers(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/public/careers/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writeError(w, apperr.NotFound("careers page not found"))
		return
	}
	tenantRef := parts[0]
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		limit := queryLimit(r, 50, 100)
		view, err := s.sys.Recruiting.PublicCareers(r.Context(), tenantRef, limit)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	case len(parts) == 3 && parts[1] == "jobs" && r.Method == http.MethodGet:
		view, err := s.sys.Recruiting.PublicJob(r.Context(), tenantRef, parts[2])
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	case len(parts) == 4 && parts[1] == "jobs" && parts[3] == "apply" && r.Method == http.MethodPost:
		var body struct {
			Name       string `json:"name"`
			Email      string `json:"email"`
			Phone      string `json:"phone"`
			ResumeText string `json:"resume_text"`
			Consent    string `json:"consent"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		req := recruitingapp.PublicApplyRequest{
			Name: body.Name, Email: body.Email, Phone: body.Phone, ResumeText: body.ResumeText,
			Consent: body.Consent, IP: clientIP(r), UserAgent: r.UserAgent(),
		}
		// The public application writes a candidate, an application, a consent
		// row and an outbox event. When the per-request UnitOfWork is
		// configured (PostgreSQL durable mode), all of them must commit or roll
		// back together; the transaction is opened for the resolved tenant.
		if s.publicTenantID == nil {
			result, err := s.sys.Recruiting.ApplyPublicJob(r.Context(), tenantRef, parts[2], req)
			if err != nil {
				writeError(w, err)
				return
			}
			writeJSON(w, http.StatusCreated, result)
			return
		}
		tenantID, err := s.publicTenantID(r.Context(), tenantRef)
		if err != nil {
			writeError(w, err)
			return
		}
		if s.runInTx == nil {
			result, err := s.sys.Recruiting.ApplyPublicJob(r.Context(), tenantRef, parts[2], req)
			if err != nil {
				writeError(w, err)
				return
			}
			writeJSON(w, http.StatusCreated, result)
			return
		}
		var result *recruitingapp.PublicApplicationResult
		txErr := s.runInTx(r.Context(), tenantID, func(txCtx context.Context) error {
			var applyErr error
			result, applyErr = s.sys.Recruiting.ApplyPublicJob(txCtx, tenantRef, parts[2], req)
			return applyErr
		})
		if txErr != nil {
			writeError(w, txErr)
			return
		}
		writeJSON(w, http.StatusCreated, result)
	default:
		writeError(w, apperr.NotFound("careers page not found"))
	}
}

// queryLimit reads ?limit= bounded to [1, max].
func queryLimit(r *http.Request, def, max int) int {
	raw := strings.TrimSpace(r.URL.Query().Get("limit"))
	n := 0
	for _, ch := range raw {
		if ch < '0' || ch > '9' {
			return def
		}
		n = n*10 + int(ch-'0')
		if n > max {
			return max
		}
	}
	if n <= 0 {
		return def
	}
	return n
}

// clientIP returns the caller's address without trusting X-Forwarded-For from
// untrusted clients; the TCP remote address is what is recorded on the consent.
func clientIP(r *http.Request) string {
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	return strings.Trim(host, "[]")
}
