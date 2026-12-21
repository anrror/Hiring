package httpapi

import (
	"net/http"
	"strings"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
)

// Tenant API key management (admin only). The raw key is returned exactly once
// at creation; listing shows only the prefix and metadata.
//
//	GET  /api/api-keys          list keys (no raw material)
//	POST /api/api-keys          create {name, scopes, ttl_hours}
//	POST /api/api-keys/{id}/revoke
func (s *Server) handleAPIKeys(w http.ResponseWriter, r *http.Request) {
	if _, _, err := auth.Guard(r.Context(), auth.RoleAdmin); err != nil {
		writeError(w, err)
		return
	}
	switch r.Method {
	case http.MethodGet:
		keys, err := s.ident.ListAPIKeys(r.Context())
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"api_keys": keys,
			"scopes":   auth.MachineScopes(),
		})
	case http.MethodPost:
		var body struct {
			Name     string   `json:"name"`
			Scopes   []string `json:"scopes"`
			TTLHours int      `json:"ttl_hours"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		var ttl = 0
		if body.TTLHours < 0 || body.TTLHours > 24*365 {
			writeError(w, apperr.Invalid("ttl_hours must be between 0 and 8760"))
			return
		}
		ttl = body.TTLHours
		result, err := s.ident.CreateAPIKey(r.Context(), body.Name, body.Scopes, hours(ttl))
		if err != nil {
			writeError(w, err)
			return
		}
		// The raw key is only in this response. Never log it.
		writeJSON(w, http.StatusCreated, result)
	default:
		writeError(w, apperr.Invalid("method not allowed"))
	}
}

func (s *Server) handleAPIKeyAction(w http.ResponseWriter, r *http.Request) {
	if _, _, err := auth.Guard(r.Context(), auth.RoleAdmin); err != nil {
		writeError(w, err)
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/api-keys/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] != "revoke" {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	if err := s.ident.RevokeAPIKey(r.Context(), parts[0]); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// hours converts an hour count to a duration without importing time in callers.
func hours(n int) time.Duration { return time.Duration(n) * time.Hour }
