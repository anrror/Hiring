package httpapi

import (
	"net/http"
	"strings"

	memoryapp "github.com/anrror/Hiring/go/internal/memory/application"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
)

// Hiring Memory HTTP surface (admin/recruiter write, admin/recruiter/auditor
// read). Tenant is always taken from the verified session, never from input.
// No machine scope reaches these routes (fail-closed in scope.go).

func (s *Server) handleMemory(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rows, err := s.sys.Memory.List(r.Context(), 200)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"memory": rows})
	case http.MethodPost:
		var body struct {
			Kind    string `json:"kind"`
			Title   string `json:"title"`
			Content string `json:"content"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		v, err := s.sys.Memory.Create(r.Context(), memoryapp.CreateRequest{Kind: body.Kind, Title: body.Title, Content: body.Content})
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, v)
	default:
		writeError(w, apperr.Invalid("method not allowed"))
	}
}

func (s *Server) handleMemoryAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/hiring-memory/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) != 1 || parts[0] == "" {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	id := parts[0]
	if r.Method == http.MethodGet {
		v, err := s.sys.Memory.Get(r.Context(), id)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
		return
	}
	if r.Method == http.MethodPatch {
		var body struct {
			Title   *string `json:"title"`
			Content *string `json:"content"`
			Active  *bool   `json:"active"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		v, err := s.sys.Memory.Update(r.Context(), id, memoryapp.UpdateRequest{Title: body.Title, Content: body.Content, Active: body.Active})
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
		return
	}
	writeError(w, apperr.NotFound("route not found"))
}
