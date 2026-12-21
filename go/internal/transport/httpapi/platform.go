package httpapi

import (
	"net/http"
	"strings"
	"time"

	billingapp "github.com/anrror/Hiring/go/internal/billing/application"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	tenantapp "github.com/anrror/Hiring/go/internal/tenant/application"
)

func authPlatform(r *http.Request) (auth.Principal, error) {
	return auth.PlatformGuard(r.Context())
}

// handlePlatformDeadLetters lists outbox dead letters for operator inspection.
// Dead letters are kept when a consumer fails repeatedly; the payload is not
// returned (it can contain candidate-derived data), only identity, attempts,
// error and timestamps.
func (s *Server) handlePlatformDeadLetters(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	if _, err := authPlatform(r); err != nil {
		writeError(w, err)
		return
	}
	if s.sys.Outbox == nil {
		writeError(w, apperr.Unavailable("OUTBOX_UNAVAILABLE", "this deployment does not use a dead-letter outbox"))
		return
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := parsePositiveInt(raw, 500)
		if err != nil {
			writeError(w, err)
			return
		}
		limit = n
	}
	rows, err := s.sys.Outbox.DeadLetters(r.Context(), limit)
	if err != nil {
		writeError(w, apperr.Unavailable("OUTBOX_NOT_SUPPORTED", "outbox dead letters are not available in this mode"))
		return
	}
	views := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		views = append(views, map[string]any{
			"id": row.ID, "tenant_id": row.TenantID, "name": row.Name,
			"attempts": row.Attempts, "last_error": row.LastError,
			"occurred_at": row.OccurredAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"dead_letters": views})
}

// handlePlatformDeadLetterAction requeues one dead-lettered row after the
// operator fixed the consumer. Requeue resets its attempt budget.
func (s *Server) handlePlatformDeadLetterAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/platform/dead-letters/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || parts[1] != "requeue" {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	if _, err := authPlatform(r); err != nil {
		writeError(w, err)
		return
	}
	if s.sys.Outbox == nil {
		writeError(w, apperr.Unavailable("OUTBOX_UNAVAILABLE", "this deployment does not use a dead-letter outbox"))
		return
	}
	if err := s.sys.Outbox.Requeue(r.Context(), parts[0]); err != nil {
		writeError(w, apperr.Conflict("dead letter could not be requeued: "+err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "requeued": parts[0]})
}

// parsePositiveInt parses a positive integer query parameter.
func parsePositiveInt(s string, max int) (int, error) {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, apperr.Invalid("invalid integer")
		}
		n = n*10 + int(c-'0')
		if n > max {
			return 0, apperr.Invalid("integer too large")
		}
	}
	if n == 0 {
		return 0, apperr.Invalid("must be positive")
	}
	return n, nil
}

// Platform control-plane transport. These endpoints are for InterviewOS
// operators managing tenants; they are separate from tenant APIs, use a
// separate cookie, and every use case re-checks auth.PlatformGuard.

func (s *Server) handlePlatformLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decode(r, &body); err != nil {
		writeError(w, apperr.Invalid("invalid json"))
		return
	}
	res, err := s.ident.LoginPlatform(r.Context(), body.Email, body.Password)
	if err != nil {
		writeError(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: "ios_platform_session", Value: res.Token, HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Path: "/api/platform", MaxAge: 8 * 3600,
	})
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handlePlatformLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie("ios_platform_session"); err == nil && cookie.Value != "" {
		_ = s.ident.RevokePlatformSession(r.Context(), cookie.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: "ios_platform_session", Value: "", Path: "/api/platform", MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handlePlatformSession(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie("ios_platform_session")
	if err != nil || cookie.Value == "" {
		writeJSON(w, http.StatusOK, map[string]any{"platform_admin": nil})
		return
	}
	p, err := s.ident.AuthenticatePlatform(r.Context(), cookie.Value)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"platform_admin": nil})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"platform_admin": map[string]any{"user_id": p.UserID}})
}

func (s *Server) handlePlatformTenants(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if _, err := authPlatform(r); err != nil {
			writeError(w, err)
			return
		}
		limit := 50
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, err := parsePositiveInt(raw, 200); err == nil {
				limit = n
			}
		}
		rows, err := s.sys.Tenants.List(r.Context(), limit)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tenants": rows})
	case http.MethodPost:
		var body struct {
			Slug      string `json:"slug"`
			Name      string `json:"name"`
			Region    string `json:"region"`
			Isolation string `json:"isolation"`
			Cell      string `json:"cell"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		v, err := s.sys.Tenants.Create(r.Context(), tenantapp.CreateRequest{
			Slug: body.Slug, Name: body.Name, Region: body.Region, Isolation: body.Isolation, Cell: body.Cell,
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

func (s *Server) handlePlatformTenantAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/platform/tenants/")
	parts := strings.Split(rest, "/")
	if len(parts) == 3 && parts[1] == "subscription" && parts[2] == "cancel" {
		// POST /api/platform/tenants/{id}/subscription/cancel
		if _, err := s.sys.Tenants.Get(r.Context(), parts[0]); err != nil {
			writeError(w, err)
			return
		}
		s.handlePlatformTenantCommercial(w, r, parts[0], "subscription/cancel")
		return
	}
	if len(parts) != 2 || parts[0] == "" {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	id, action := parts[0], parts[1]
	if action == "usage" {
		if r.Method != http.MethodGet {
			writeError(w, apperr.Invalid("method not allowed"))
			return
		}
		s.handlePlatformTenantUsage(w, r, id)
		return
	}
	// Commercial state (subscription / invoice) is handled by the billing
	// handler; the tenant must exist, which the platform control plane verifies.
	if action == "billing" || action == "subscription" || action == "invoice" {
		if _, err := s.sys.Tenants.Get(r.Context(), id); err != nil {
			writeError(w, err)
			return
		}
		if s.handlePlatformTenantCommercial(w, r, id, action) {
			return
		}
	}
	if action == "quota" {
		if r.Method != http.MethodPost {
			writeError(w, apperr.Invalid("method not allowed"))
			return
		}
		var body struct {
			IncludedHours float64 `json:"included_hours"`
			Mode          string  `json:"mode"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		if _, err := s.sys.Tenants.Get(r.Context(), id); err != nil {
			writeError(w, err)
			return
		}
		if err := s.sys.Billing.PlatformSetTenantQuota(r.Context(), id, billingapp.QuotaPolicy{
			IncludedHours: body.IncludedHours, Mode: body.Mode,
		}); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	var (
		v   *tenantapp.View
		err error
	)
	switch action {
	case "suspend":
		v, err = s.sys.Tenants.Suspend(r.Context(), id)
	case "reactivate":
		v, err = s.sys.Tenants.Reactivate(r.Context(), id)
	case "close":
		v, err = s.sys.Tenants.Close(r.Context(), id)
	case "cell":
		var body struct {
			Cell string `json:"cell"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		v, err = s.sys.Tenants.AssignCell(r.Context(), id, body.Cell)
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

// handlePlatformTenantUsage reports a tenant's metered usage and quota. The
// platform admin does not get a tenant-less data path: queries run in the
// tenant's transaction under tenant RLS.
func (s *Server) handlePlatformTenantUsage(w http.ResponseWriter, r *http.Request, tenantID string) {
	if _, err := authPlatform(r); err != nil {
		writeError(w, err)
		return
	}
	if _, err := s.sys.Tenants.Get(r.Context(), tenantID); err != nil {
		writeError(w, err)
		return
	}
	view, err := s.sys.Billing.PlatformTenantUsage(r.Context(), tenantID, time.Time{}, time.Time{})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}
