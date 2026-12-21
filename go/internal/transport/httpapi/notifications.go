package httpapi

import (
	"net/http"
	"strings"

	notificationapp "github.com/anrror/Hiring/go/internal/notifications/application"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
)

// Notification outbox HTTP surface.
//
//   GET  /api/notifications                 list the tenant's outbox
//   POST /api/notifications                 queue a notification
//   POST /api/notifications/{id}/sent       a human records that it was sent
//   POST /api/applications/{id}/interview-invite
//                                            compose invite: session + consent
//                                            link + queued notification
//
// This is a local outbox, not a delivery provider. "queued" means recorded for
// a human to send; only a human marks it sent. Machine (API key) principals are
// refused at the service boundary and the scope table does not list these
// routes (fail closed).

func (s *Server) handleNotifications(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rows, err := s.sys.Notifications.List(r.Context(), queryLimit(r, 100, 500))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"notifications": rows})
	case http.MethodPost:
		var body struct {
			Template string `json:"template"`
			ToEmail  string `json:"to_email"`
			Subject  string `json:"subject"`
			Body     string `json:"body"`
			Link     string `json:"link"`
			RefType  string `json:"ref_type"`
			RefID    string `json:"ref_id"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		v, err := s.sys.Notifications.Queue(r.Context(), notificationapp.QueueRequest{
			Template: body.Template, ToEmail: body.ToEmail, Subject: body.Subject,
			Body: body.Body, Link: body.Link, RefType: body.RefType, RefID: body.RefID,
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

func (s *Server) handleNotificationAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/notifications/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 1 && parts[0] != "" && r.Method == http.MethodGet {
		v, err := s.sys.Notifications.Get(r.Context(), parts[0])
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
		return
	}
	if r.Method != http.MethodPost || len(parts) != 2 || parts[0] == "" || parts[1] != "sent" {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	v, err := s.sys.Notifications.MarkSent(r.Context(), parts[0])
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// handleInterviewInvite is POST /api/applications/{id}/interview-invite. The
// orchestration itself lives in the composition root (System.InviteApplication)
// so transport does not sequence cross-context writes; this handler only
// decodes, delegates and maps the response.
func (s *Server) handleInterviewInvite(w http.ResponseWriter, r *http.Request, applicationID string) {
	if r.Method != http.MethodPost {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	if s.sys.Notifications == nil {
		writeError(w, apperr.Unavailable("NOTIFICATIONS_NOT_CONFIGURED", "notification outbox is not configured"))
		return
	}
	base := s.publicBaseURL
	if base == "" {
		writeError(w, apperr.Unavailable("PUBLIC_BASE_URL_NOT_CONFIGURED", "PUBLIC_BASE_URL is required to issue a candidate consent link"))
		return
	}
	result, err := s.sys.InviteApplication(r.Context(), applicationID, base)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}
