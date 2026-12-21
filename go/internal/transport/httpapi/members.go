package httpapi

import (
	"net/http"
	"strings"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
)

// ---- tenant members ----
//
// Team administration: list members, add a member, change a role, deactivate
// and reactivate. All tenant-scoped; the application service enforces the admin
// role and the "last active admin" invariant. Member data never includes
// password hashes or MFA secrets. Machine API keys are not granted any /api/members
// scope (the scope map is fail-closed), so only a human admin can manage the team.

func (s *Server) handleMembers(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		members, err := s.ident.ListMembers(r.Context())
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"members": members})
	case http.MethodPost:
		if _, _, err := auth.Guard(r.Context(), auth.RoleAdmin); err != nil {
			writeError(w, err)
			return
		}
		var body struct {
			Email    string `json:"email"`
			Name     string `json:"name"`
			Password string `json:"password"`
			Role     string `json:"role"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		v, err := s.ident.CreateMember(r.Context(), identityCreateMemberRequest(body.Email, body.Name, body.Password, body.Role))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, v)
	default:
		writeError(w, apperr.Invalid("method not allowed"))
	}
}

func (s *Server) handleMemberAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/members/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || parts[0] == "" {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	id, action := parts[0], parts[1]
	var (
		v   any
		err error
	)
	switch action {
	case "role":
		var body struct {
			Role string `json:"role"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		v, err = s.ident.ChangeMemberRole(r.Context(), id, body.Role)
	case "deactivate":
		v, err = s.ident.DeactivateMember(r.Context(), id)
	case "reactivate":
		v, err = s.ident.ReactivateMember(r.Context(), id)
	default:
		writeError(w, apperr.NotFound("unknown action"))
		return
	}
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}
