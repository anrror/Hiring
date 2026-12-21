package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	interviewapp "github.com/anrror/Hiring/go/internal/interview/application"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
)

// ---- rubrics ----
//
// Rubrics are the scoring standards an interview scorecard is pinned to. Their
// versions are immutable: a new version is appended and earlier versions (and
// scorecards referencing them) are never edited. Admins and recruiters define
// rubrics; every authenticated tenant member may read them. Machine API keys
// are not granted any /api/rubrics scope (the scope map is fail-closed).

func (s *Server) handleRubrics(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rows, err := s.sys.Interview.ListRubrics(r.Context(), 50)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"rubrics": rows})
	case http.MethodPost:
		var body struct {
			Name         string `json:"name"`
			Description  string `json:"description"`
			Competencies []struct {
				ID       string            `json:"id"`
				Name     string            `json:"name"`
				Keywords []string          `json:"keywords"`
				Anchors  map[string]string `json:"anchors"`
			} `json:"competencies"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		comps := make([]interviewapp.CompetencyInput, 0, len(body.Competencies))
		for _, c := range body.Competencies {
			anchors := make(map[int]string, len(c.Anchors))
			for key, text := range c.Anchors {
				score, convErr := strconv.Atoi(strings.TrimSpace(key))
				if convErr != nil {
					writeError(w, apperr.Invalid("competency anchors must use integer scores 1..5"))
					return
				}
				anchors[score] = text
			}
			comps = append(comps, interviewapp.CompetencyInput{ID: c.ID, Name: c.Name, Keywords: c.Keywords, Anchors: anchors})
		}
		v, err := s.sys.Interview.CreateRubric(r.Context(), interviewapp.CreateRubricRequest{
			Name: body.Name, Description: body.Description, Competencies: comps,
		})
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, v)
	default:
		writeError(w, apperr.Invalid("method not allowed"))
	}
}

func (s *Server) handleRubricAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/rubrics/")
	parts := strings.Split(rest, "/")
	if parts[0] == "" {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	id := parts[0]
	if len(parts) == 1 && r.Method == http.MethodGet {
		v, err := s.sys.Interview.GetRubric(r.Context(), id)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
		return
	}
	if len(parts) == 2 && parts[1] == "versions" && r.Method == http.MethodPost {
		var body struct {
			Competencies []struct {
				ID       string            `json:"id"`
				Name     string            `json:"name"`
				Keywords []string          `json:"keywords"`
				Anchors  map[string]string `json:"anchors"`
			} `json:"competencies"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		comps := make([]interviewapp.CompetencyInput, 0, len(body.Competencies))
		for _, c := range body.Competencies {
			anchors := make(map[int]string, len(c.Anchors))
			for key, text := range c.Anchors {
				score, convErr := strconv.Atoi(strings.TrimSpace(key))
				if convErr != nil {
					writeError(w, apperr.Invalid("competency anchors must use integer scores 1..5"))
					return
				}
				anchors[score] = text
			}
			comps = append(comps, interviewapp.CompetencyInput{ID: c.ID, Name: c.Name, Keywords: c.Keywords, Anchors: anchors})
		}
		v, err := s.sys.Interview.AddRubricVersion(r.Context(), id, interviewapp.AddRubricVersionRequest{Competencies: comps})
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, v)
		return
	}
	writeError(w, apperr.NotFound("route not found"))
}
