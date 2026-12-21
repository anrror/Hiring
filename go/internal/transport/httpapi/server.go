// Package httpapi is the external REST transport. It authenticates requests,
// decodes JSON, calls application use cases and maps errors to stable HTTP
// status/codes. It never touches repositories or the database directly.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"

	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	"github.com/anrror/Hiring/go/internal/integration"
	interviewdomain "github.com/anrror/Hiring/go/internal/interview/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/events"
	"github.com/anrror/Hiring/go/internal/platform/metrics"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
	recruitingapp "github.com/anrror/Hiring/go/internal/recruiting/application"
)

type Server struct {
	sys   *integration.System
	ident *identityapp.Service
	// runInTx, when set, wraps each authenticated request in a tenant
	// transaction (UnitOfWork). Aggregate writes and outbox Append then commit
	// atomically. Nil in in-memory mode.
	runInTx func(ctx context.Context, tenantID string, fn func(ctx context.Context) error) error
	// publicBaseURL is the externally reachable origin used to build candidate
	// links (for example the consent link). Empty means the response returns the
	// token without a link.
	publicBaseURL string
	// publicTenantID resolves a public careers tenant reference (slug or id)
	// to its tenant id so the public application can run inside that tenant's
	// transaction. Nil in in-memory mode (no transaction to open).
	publicTenantID func(ctx context.Context, slugOrID string) (string, error)
	// ready, when set, is the readiness check used by /api/ready. It returns an
	// error when a required dependency (database) is unreachable. Nil means
	// "in-memory mode, always ready".
	ready func(ctx context.Context) error
	// optional 3rd-party / dependency checks reported by /api/ready.
	// No secret values are ever included.
	info func() map[string]any
	// metrics registry and optional gauge refresher (see WithMetrics).
	reg              *metrics.Registry
	metricsCollector func(ctx context.Context, r *metrics.Registry)
}

func New(sys *integration.System, ident *identityapp.Service) *Server {
	return &Server{sys: sys, ident: ident}
}

// WithReadiness enables the dependency readiness probe used by /api/ready.
func (s *Server) WithReadiness(fn func(ctx context.Context) error) *Server {
	s.ready = fn
	return s
}

// WithRuntimeInfo attaches non-sensitive runtime information (for example the
// database mode) to /api/ready, so operators can tell which adapters a process
// is running with. It must never return secrets.
func (s *Server) WithRuntimeInfo(fn func() map[string]any) *Server {
	s.info = fn
	return s
}

// WithUnitOfWork enables the per-request tenant transaction. The integration
// composition root supplies the function so transport does not import pgx.
func (s *Server) WithUnitOfWork(fn func(ctx context.Context, tenantID string, fn func(ctx context.Context) error) error) *Server {
	s.runInTx = fn
	return s
}

// WithPublicBaseURL sets the externally reachable origin used to build
// candidate-facing links. It is configuration, never a request value.
func (s *Server) WithPublicBaseURL(base string) *Server {
	s.publicBaseURL = strings.TrimSpace(base)
	return s
}

// WithPublicTenantResolver lets the unauthenticated public application open a
// tenant transaction (the same UnitOfWork) after resolving the tenant from the
// URL. In-memory mode leaves it nil and runs without a transaction.
func (s *Server) WithPublicTenantResolver(fn func(ctx context.Context, slugOrID string) (string, error)) *Server {
	s.publicTenantID = fn
	return s
}

// Handler returns the HTTP handler with routes registered.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.HandleFunc("/api/ready", s.handleReady)
	mux.HandleFunc("/metrics", s.handleMetrics)
	mux.HandleFunc("/api/oidc/.well-known/openid-configuration", s.handleOIDCDiscovery)
	// Public careers page: unauthenticated, tenant resolved by slug/id from the
	// URL and consent-gated for submissions. Never wrapped with withAuth.
	mux.HandleFunc("/api/public/careers/", s.handlePublicCareers)
	mux.HandleFunc("/api/payments", s.withAuth(s.handlePayments))
	mux.HandleFunc("/api/payments/", s.withAuth(s.handlePaymentAction))
	mux.HandleFunc("/api/notifications", s.withAuth(s.handleNotifications))
	mux.HandleFunc("/api/notifications/", s.withAuth(s.handleNotificationAction))
	// Candidate consent link: unauthenticated, token-addressed. The candidate
	// grant/refuse/withdraw decision runs here, never through a recruiter.
	mux.HandleFunc("/api/public/consent/", s.handlePublicConsent)
	mux.HandleFunc("/api/auth/login", s.handleLogin)
	mux.HandleFunc("/api/auth/logout", s.handleLogout)
	mux.HandleFunc("/api/auth/session", s.handleSession)
	mux.HandleFunc("/api/auth/mfa", s.withAuth(s.handleMFA))
	mux.HandleFunc("/api/auth/mfa/", s.withAuth(s.handleMFAAction))
	mux.HandleFunc("/api/jobs", s.withAuth(s.handleJobs))
	mux.HandleFunc("/api/jobs/", s.withAuth(s.handleJobAction))
	mux.HandleFunc("/api/applications", s.withAuth(s.handleApplications))
	mux.HandleFunc("/api/applications/", s.withAuth(s.handleApplicationAction))
	mux.HandleFunc("/api/interviews", s.withAuth(s.handleInterviews))
	mux.HandleFunc("/api/interviews/", s.withAuth(s.handleInterviewAction))
	mux.HandleFunc("/api/rubrics", s.withAuth(s.handleRubrics))
	mux.HandleFunc("/api/rubrics/", s.withAuth(s.handleRubricAction))
	mux.HandleFunc("/api/evaluations", s.withAuth(s.handleEvaluations))
	mux.HandleFunc("/api/evaluations/", s.withAuth(s.handleEvaluationAction))
	mux.HandleFunc("/api/offers", s.withAuth(s.handleOffers))
	mux.HandleFunc("/api/offers/", s.withAuth(s.handleOfferAction))
	mux.HandleFunc("/api/agent-runs", s.withAuth(s.handleAgentRuns))
	mux.HandleFunc("/api/agent-runs/", s.withAuth(s.handleAgentRunAction))
	mux.HandleFunc("/api/audit", s.withAuth(s.handleAudit))
	mux.HandleFunc("/api/audit/export", s.withAuth(s.handleAuditExport))
	mux.HandleFunc("/api/hiring-memory", s.withAuth(s.handleMemory))
	mux.HandleFunc("/api/hiring-memory/", s.withAuth(s.handleMemoryAction))
	mux.HandleFunc("/api/usage", s.withAuth(s.handleUsage))
	mux.HandleFunc("/api/billing", s.withAuth(s.handleBilling))
	mux.HandleFunc("/api/invoices/", s.withAuth(s.handleInvoices))
	mux.HandleFunc("/api/payment-intents", s.withAuth(s.handlePaymentIntents))
	mux.HandleFunc("/api/payment-intents/", s.withAuth(s.handlePaymentIntentAction))
	mux.HandleFunc("/api/api-keys", s.withAuth(s.handleAPIKeys))
	mux.HandleFunc("/api/api-keys/", s.withAuth(s.handleAPIKeyAction))
	mux.HandleFunc("/api/members", s.withAuth(s.handleMembers))
	mux.HandleFunc("/api/members/", s.withAuth(s.handleMemberAction))
	// Platform administration (control plane). Uses its own session cookie and
	// guards; it never accepts a tenant id from the body for tenant-scoped data.
	mux.HandleFunc("/api/platform/auth/login", s.handlePlatformLogin)
	mux.HandleFunc("/api/platform/auth/logout", s.handlePlatformLogout)
	mux.HandleFunc("/api/platform/auth/session", s.handlePlatformSession)
	mux.HandleFunc("/api/platform/tenants", s.withPlatformAuth(s.handlePlatformTenants))
	mux.HandleFunc("/api/platform/tenants/", s.withPlatformAuth(s.handlePlatformTenantAction))
	mux.HandleFunc("/api/platform/plans", s.withPlatformAuth(s.handlePlatformPlans))
	mux.HandleFunc("/api/platform/invoices", s.withPlatformAuth(s.handlePlatformInvoices))
	mux.HandleFunc("/api/platform/invoices/", s.withPlatformAuth(s.handlePlatformInvoiceAction))
	mux.HandleFunc("/api/platform/dead-letters", s.withPlatformAuth(s.handlePlatformDeadLetters))
	mux.HandleFunc("/api/platform/dead-letters/", s.withPlatformAuth(s.handlePlatformDeadLetterAction))
	return s.withRequestContext(mux)
}

// ---- auth helpers ----

type ctxKey int

const (
	principalKey ctxKey = iota
	tenantKey
)

// withAuth resolves the session from the cookie (or an API key from the
// Authorization: Bearer header) and injects Principal+Tenant.
func (s *Server) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var (
			p   auth.Principal
			err error
		)
		cookie, cerr := r.Cookie("ios_session")
		switch {
		case cerr == nil && cookie.Value != "":
			p, err = s.ident.AuthenticateAsTenant(r.Context(), cookie.Value, "")
		case strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "):
			// Machine credentials: authority is the explicit scope list. The
			// transport enforces it below; services still see the tenant.
			p, err = s.ident.AuthenticateAPIKey(r.Context(), strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")))
		default:
			writeError(w, apperr.Unauthenticated("authentication required"))
			return
		}
		if err != nil {
			writeError(w, err)
			return
		}
		if err := authorizeMachine(p, r.Method, r.URL.Path); err != nil {
			writeError(w, err)
			return
		}
		ctx := auth.With(r.Context(), p)
		ctx = tenant.With(ctx, p.TenantID)
		if s.runInTx == nil {
			next(w, r.WithContext(ctx))
			return
		}
		// Buffer the response until the tenant transaction commits. Success
		// commits then flushes; an error response rolls back and still flushes
		// the handler's own error; a commit failure discards the buffered
		// success and returns a 500 instead of reporting success for data that
		// was rolled back.
		buf := &bufferedResponse{header: http.Header{}}
		// ctx already carries the principal and tenant; the transaction binds
		// on top of it so handlers see authentication inside the transaction.
		txErr := s.runInTx(ctx, string(p.TenantID), func(txCtx context.Context) error {
			next(buf, r.WithContext(txCtx))
			if buf.status >= http.StatusBadRequest {
				return errRollbackResponse
			}
			return nil
		})
		switch {
		case txErr == nil:
			buf.flush(w)
		case errors.Is(txErr, errRollbackResponse):
			buf.flush(w)
		default:
			log.Printf("request transaction failed: %v", txErr)
			if buf.status >= http.StatusBadRequest {
				buf.flush(w)
			} else {
				writeError(w, apperr.Internal(txErr))
			}
		}
	}
}

// withPlatformAuth resolves the platform operator session. It does NOT attach a
// tenant: platform admins are not tenant members and must never reach tenant
// use cases.
func (s *Server) withPlatformAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie("ios_platform_session")
		if err != nil || cookie.Value == "" {
			writeError(w, apperr.Unauthenticated("platform authentication required"))
			return
		}
		p, err := s.ident.AuthenticatePlatform(r.Context(), cookie.Value)
		if err != nil {
			writeError(w, err)
			return
		}
		if !p.PlatformAdmin {
			writeError(w, apperr.Forbidden("platform administrator required"))
			return
		}
		next(w, r.WithContext(auth.With(r.Context(), p)))
	}
}

// handleOIDCDiscovery exposes the minimal OIDC discovery metadata for the
// self-hosted authorization-code provider. Token issuance/signing (RS256) is not
// implemented yet; the endpoint must not claim supported algorithms it cannot
// sign.
func (s *Server) handleOIDCDiscovery(w http.ResponseWriter, r *http.Request) {
	issuer := "http://" + r.Host
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                   issuer,
		"authorization_endpoint":   issuer + "/oauth2/authorize",
		"token_endpoint":           issuer + "/oauth2/token",
		"jwks_uri":                 issuer + "/oauth2/jwks",
		"response_types_supported": []string{"code"},
		"subject_types_supported":  []string{"public"},
		// id_token signing is not implemented; advertise no signing algos.
		"id_token_signing_alg_values_supported": []string{},
		"scopes_supported":                      []string{"openid", "profile", "email"},
	})
}

// handleLogout revokes the session server-side and clears the cookie.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie("ios_session"); err == nil && cookie.Value != "" {
		_ = s.ident.RevokeSession(r.Context(), cookie.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: "ios_session", Value: "", Path: "/", MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		TenantID string `json:"tenant_id"`
		MFACode  string `json:"mfa_code"`
	}
	if err := decode(r, &body); err != nil {
		writeError(w, apperr.Invalid("invalid json"))
		return
	}
	res, err := s.ident.LoginWithCode(r.Context(), body.Email, body.Password, body.TenantID, body.MFACode)
	if err != nil {
		writeError(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: "ios_session", Value: res.Token, HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Path: "/", MaxAge: 12 * 3600,
	})
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie("ios_session")
	if err != nil || cookie.Value == "" {
		writeJSON(w, http.StatusOK, map[string]any{"user": nil})
		return
	}
	p, err := s.ident.AuthenticateAsTenant(r.Context(), cookie.Value, "")
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"user": nil})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": map[string]any{"id": p.UserID, "role": string(p.Role), "tenant_id": string(p.TenantID)}})
}

// ---- jobs ----

func (s *Server) handleJobs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		var req struct {
			Title        string   `json:"title"`
			Dept         string   `json:"dept"`
			Location     string   `json:"location"`
			Headcount    int      `json:"headcount"`
			JD           string   `json:"jd"`
			Requirements []string `json:"requirements"`
			RubricID     string   `json:"rubric_id"`
		}
		if err := decode(r, &req); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		job, err := s.sys.Recruiting.CreateJob(r.Context(), recruitingJobReq(req))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, job)
	case http.MethodGet:
		jobs, err := s.sys.Recruiting.ListJobs(r.Context(), 100)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs})
	default:
		writeError(w, apperr.Invalid("method not allowed"))
	}
}

func (s *Server) handleJobAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/jobs/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || r.Method != http.MethodPost {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	id, action := parts[0], parts[1]
	var err error
	switch action {
	case "submit":
		err = s.sys.Recruiting.SubmitJob(r.Context(), id)
	case "approve":
		err = s.sys.Recruiting.ApproveJob(r.Context(), id)
	case "publish":
		err = s.sys.Recruiting.PublishJob(r.Context(), id)
	case "pause":
		err = s.sys.Recruiting.PauseJob(r.Context(), id)
	case "resume":
		err = s.sys.Recruiting.ResumeJob(r.Context(), id)
	case "close":
		err = s.sys.Recruiting.CloseJob(r.Context(), id)
	default:
		writeError(w, apperr.NotFound("unknown action"))
		return
	}
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- applications ----

func (s *Server) handleApplications(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	var req struct {
		JobID          string `json:"job_id"`
		CandidateName  string `json:"candidate_name"`
		CandidateEmail string `json:"candidate_email"`
		CandidatePhone string `json:"candidate_phone"`
		Source         string `json:"source"`
		ResumeText     string `json:"resume_text"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, apperr.Invalid("invalid json"))
		return
	}
	app, err := s.sys.Recruiting.CreateApplication(r.Context(), recruitingAppReq(req))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, app)
}

func (s *Server) handleApplicationAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/applications/")
	parts := strings.Split(rest, "/")
	if len(parts) == 2 && parts[0] != "" && parts[1] == "interview-invite" {
		s.handleInterviewInvite(w, r, parts[0])
		return
	}
	if len(parts) != 2 || r.Method != http.MethodPost || parts[1] != "move" {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	var body struct {
		Stage string `json:"stage"`
	}
	if err := decode(r, &body); err != nil {
		writeError(w, apperr.Invalid("invalid json"))
		return
	}
	app, err := s.sys.Recruiting.MoveApplication(r.Context(), parts[0], domainStage(body.Stage))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, app)
}

// ---- interviews ----

func (s *Server) handleInterviews(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		var req struct {
			JobID         string `json:"job_id"`
			Title         string `json:"title"`
			CandidateID   string `json:"candidate_id"`
			InterviewerID string `json:"interviewer_id"`
			RubricID      string `json:"rubric_id"`
		}
		if err := decode(r, &req); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		sess, err := s.sys.Interview.CreateSession(r.Context(), interviewSessionReq(req))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, sess)
	case http.MethodGet:
		rows, err := s.sys.Interview.ListSessions(r.Context(), 20)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"interviews": rows})
	default:
		writeError(w, apperr.Invalid("method not allowed"))
	}
}

func (s *Server) handleInterviewAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/interviews/")
	if strings.HasSuffix(strings.Trim(rest, "/"), "/consent-link") {
		s.handleConsentLinkAction(w, r)
		return
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || parts[0] == "" {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	id, action := parts[0], parts[1]
	if action == "transcript" {
		switch r.Method {
		case http.MethodGet:
			v, err := s.sys.Interview.LatestTranscript(r.Context(), id)
			if err != nil {
				writeError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, v)
		case http.MethodPost:
			var body struct {
				Provider string `json:"provider"`
				Segments []struct {
					Speaker    string  `json:"speaker"`
					Channel    string  `json:"channel"`
					StartMs    int     `json:"start_ms"`
					EndMs      int     `json:"end_ms"`
					Text       string  `json:"text"`
					Confidence float64 `json:"confidence"`
				} `json:"segments"`
			}
			if err := decode(r, &body); err != nil {
				writeError(w, apperr.Invalid("invalid json"))
				return
			}
			segs := make([]interviewdomain.TranscriptSegment, len(body.Segments))
			for i, sg := range body.Segments {
				segs[i] = interviewdomain.TranscriptSegment{
					Speaker: sg.Speaker, Channel: sg.Channel, StartMs: sg.StartMs, EndMs: sg.EndMs,
					Text: sg.Text, Confidence: sg.Confidence,
				}
			}
			v, err := s.sys.Interview.AddTranscript(r.Context(), id, body.Provider, segs)
			if err != nil {
				writeError(w, err)
				return
			}
			writeJSON(w, http.StatusCreated, v)
		default:
			writeError(w, apperr.Invalid("method not allowed"))
		}
		return
	}
	if action == "observers" {
		switch r.Method {
		case http.MethodPost:
			var body struct {
				UserID string `json:"user_id"`
			}
			if err := decode(r, &body); err != nil {
				writeError(w, apperr.Invalid("invalid json"))
				return
			}
			sess, err := s.sys.Interview.AddObserver(r.Context(), id, body.UserID)
			if err != nil {
				writeError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, sess)
		case http.MethodDelete:
			userID := strings.TrimSpace(r.URL.Query().Get("user_id"))
			if userID == "" {
				var body struct {
					UserID string `json:"user_id"`
				}
				if err := decode(r, &body); err == nil {
					userID = body.UserID
				}
			}
			sess, err := s.sys.Interview.RemoveObserver(r.Context(), id, userID)
			if err != nil {
				writeError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, sess)
		default:
			writeError(w, apperr.Invalid("method not allowed"))
		}
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	switch action {
	case "consent":
		var body struct {
			Scopes      []string `json:"scopes"`
			TextVersion string   `json:"text_version"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		sess, err := s.sys.Interview.GrantConsent(r.Context(), id, body.Scopes, body.TextVersion)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, sess)
	case "decline":
		sess, err := s.sys.Interview.DeclineConsent(r.Context(), id)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, sess)
	case "withdraw":
		sess, err := s.sys.Interview.WithdrawConsent(r.Context(), id)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, sess)
	case "start-review":
		sess, err := s.sys.Interview.StartReview(r.Context(), id)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, sess)
	case "complete":
		sess, err := s.sys.Interview.Complete(r.Context(), id)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, sess)
	case "cancel":
		sess, err := s.sys.Interview.Cancel(r.Context(), id)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, sess)
	default:
		writeError(w, apperr.NotFound("unknown action"))
	}
}

// ---- evaluations ----

func (s *Server) handleEvaluations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	var req struct {
		SessionID     string   `json:"session_id"`
		RubricID      string   `json:"rubric_id"`
		RubricVersion int      `json:"rubric_version"`
		CompetencyIDs []string `json:"competency_ids"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, apperr.Invalid("invalid json"))
		return
	}
	v, err := s.sys.Evidence.CreateDraft(r.Context(), evidenceDraftReq(req))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

func (s *Server) handleEvaluationAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/evaluations/")
	parts := strings.Split(rest, "/")
	if len(parts) == 1 && parts[0] != "" && r.Method == http.MethodGet {
		v, err := s.sys.Evidence.GetEvaluation(r.Context(), parts[0])
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
		return
	}
	if len(parts) != 2 || r.Method != http.MethodPost {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	id, action := parts[0], parts[1]
	switch action {
	case "ai-draft":
		// The transcript is read from storage for the evaluation's session; a
		// transcript_text field in the request is ignored (it must not be able to
		// define the text a quote is verified against).
		var body struct {
			CompetencyID string                `json:"competency_id"`
			Comment      string                `json:"comment"`
			AIScore      int                   `json:"ai_score"`
			Items        []evidenceItemPayload `json:"items"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		v, err := s.sys.Evidence.AttachAIDraft(r.Context(), id, body.CompetencyID, body.Comment, body.AIScore, evidenceItems(body.Items), "")
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
	case "review":
		var body struct {
			CompetencyID string                `json:"competency_id"`
			Score        int                   `json:"score"`
			Comment      string                `json:"comment"`
			Items        []evidenceItemPayload `json:"items"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		v, err := s.sys.Evidence.ReviewItem(r.Context(), id, body.CompetencyID, body.Score, body.Comment, evidenceItems(body.Items))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
	case "submit":
		var body struct {
			Summary string `json:"summary"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		v, err := s.sys.Evidence.Submit(r.Context(), id, body.Summary)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
	default:
		writeError(w, apperr.NotFound("unknown action"))
	}
}

// ---- offers ----

func (s *Server) handleOffers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	var req struct {
		ApplicationID string `json:"application_id"`
		BaseSalaryFen int64  `json:"base_salary_fen"`
		BonusMonths   int    `json:"bonus_months"`
		Equity        string `json:"equity"`
		StartDate     string `json:"start_date"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, apperr.Invalid("invalid json"))
		return
	}
	o, err := s.sys.Recruiting.CreateOffer(r.Context(), recruitingOfferReq(req))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, o)
}

func (s *Server) handleOfferAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/offers/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || r.Method != http.MethodPost {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	id, action := parts[0], parts[1]
	var err error
	switch action {
	case "update":
		var body struct {
			BaseSalaryFen int64  `json:"base_salary_fen"`
			BonusMonths   int    `json:"bonus_months"`
			Equity        string `json:"equity"`
			StartDate     string `json:"start_date"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		err = s.sys.Recruiting.UpdateOffer(r.Context(), id, recruitingapp.UpdateOfferRequest{
			BaseSalaryFen: body.BaseSalaryFen, BonusMonths: body.BonusMonths, Equity: body.Equity, StartDate: body.StartDate,
		})
	case "submit":
		err = s.sys.Recruiting.SubmitOffer(r.Context(), id)
	case "approve":
		err = s.sys.Recruiting.ApproveOffer(r.Context(), id)
	case "send":
		err = s.sys.Recruiting.SendOffer(r.Context(), id)
	case "accept":
		err = s.sys.Recruiting.AcceptOffer(r.Context(), id)
	case "decline":
		err = s.sys.Recruiting.DeclineOffer(r.Context(), id)
	case "withdraw":
		err = s.sys.Recruiting.WithdrawOffer(r.Context(), id)
	default:
		writeError(w, apperr.NotFound("unknown action"))
		return
	}
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- agent runs ----

func (s *Server) handleAgentRuns(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := s.sys.Agent.ListRuns(r.Context(), 50)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"runs": rows})
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	var req struct {
		Kind          string `json:"kind"`
		InputRef      string `json:"input_ref"`
		NeedsApproval bool   `json:"needs_approval"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, apperr.Invalid("invalid json"))
		return
	}
	v, err := s.sys.Agent.StartRun(r.Context(), agentKind(req.Kind), req.InputRef, req.NeedsApproval)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

func (s *Server) handleAgentRunAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/agent-runs/")
	parts := strings.Split(rest, "/")
	if len(parts) == 1 && parts[0] != "" && r.Method == http.MethodGet {
		v, err := s.sys.Agent.GetRun(r.Context(), parts[0])
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
		return
	}
	if len(parts) != 2 || r.Method != http.MethodPost {
		writeError(w, apperr.NotFound("route not found"))
		return
	}
	id, action := parts[0], parts[1]
	switch action {
	case "execute":
		v, err := s.sys.Agent.ExecuteRun(r.Context(), id)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
	case "complete":
		var body struct {
			Provider         string `json:"provider"`
			Model            string `json:"model"`
			OutputRef        string `json:"output_ref"`
			OutputJSON       string `json:"output_json"`
			PromptTokens     int    `json:"prompt_tokens"`
			CompletionTokens int    `json:"completion_tokens"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, apperr.Invalid("invalid json"))
			return
		}
		v, err := s.sys.Agent.CompleteRun(r.Context(), id, body.Provider, body.Model, body.OutputRef, body.OutputJSON, body.PromptTokens, body.CompletionTokens)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
	case "approve", "reject":
		v, err := s.sys.Agent.Decide(r.Context(), id, action == "approve")
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
	default:
		writeError(w, apperr.NotFound("unknown action"))
	}
}

// ---- audit / usage ----

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	rows, err := s.sys.Audit.List(r.Context(), 200)
	if err != nil {
		writeError(w, err)
		return
	}
	// Map domain entries to a transport DTO so internal field names are not part
	// of the public API contract.
	views := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		views = append(views, map[string]any{
			"id":          row.ID,
			"tenant_id":   row.TenantID,
			"actor_type":  string(row.ActorType),
			"actor_id":    row.ActorID,
			"action":      row.Action,
			"entity_type": row.EntityType,
			"entity_id":   row.EntityID,
			"metadata":    row.Metadata,
			"occurred_at": row.OccurredAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"audit": views})
}

func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request) {
	// Metering/quota read model. The tenant comes from the authenticated context.
	switch r.Method {
	case http.MethodGet:
		// The usage response reports the current tenant's quota policy (if any)
		// and whether it is blocking. Detailed per-event usage is internal and
		// not exposed over HTTP to avoid leaking session metadata.
		if _, _, err := auth.Guard(r.Context(), auth.RoleAdmin, auth.RoleAuditor); err != nil {
			writeError(w, err)
			return
		}
		// Billing service requires tenant context; CheckQuota is the executable
		// read: it returns AI_QUOTA_EXCEEDED when hard mode is exhausted.
		tenantID, err := tenant.From(r.Context())
		if err != nil {
			writeError(w, apperr.Internal(err))
			return
		}
		quotaErr := s.sys.Billing.CheckQuota(r.Context(), string(tenantID))
		blocked := quotaErr != nil
		resp := map[string]any{"tenant_id": string(tenantID), "quota_blocked": blocked}
		if blocked {
			resp["quota_code"] = "AI_QUOTA_EXCEEDED"
		}
		writeJSON(w, http.StatusOK, resp)
	default:
		writeError(w, apperr.Invalid("method not allowed"))
	}
}

// ---- request/response helpers ----

func decode(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, err error) {
	var ae *apperr.Error
	if !errors.As(err, &ae) {
		ae = apperr.Internal(err)
	}
	body := map[string]any{"code": ae.Code, "message": ae.Message}
	if len(ae.Detail) > 0 {
		body["detail"] = ae.Detail
	}
	writeJSON(w, ae.HTTPStatus, map[string]any{"error": body})
}

// Avoid unused imports while types are referenced through aliases below.
var (
	_ = context.Background
	_ = events.Envelope{}
	_ = integration.ContextFor
)
