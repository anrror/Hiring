package httpapi

import (
	"context"
	"crypto/subtle"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/metrics"
)

// Prometheus metrics endpoint.
//
// The scrape endpoint is not exposed anonymously. Two deployment modes are
// supported:
//   - METRICS_TOKEN is set: the scrape must present Authorization: Bearer
//     <token> (constant-time comparison);
//   - METRICS_TOKEN is not set: the scrape requires a platform admin session
//     cookie. This makes an accidental unauthenticated exposure impossible.
//
// Only low-cardinality labels are used (method, route template, status). No
// tenant id, user id, email or candidate data is ever a label value.

const (
	metricHTTPRequests = "ios_http_requests_total"
	metricHTTPDuration = "ios_http_request_duration_seconds"
	metricPanics       = "ios_panics_total"
)

// WithMetrics enables HTTP metrics collection and the /metrics endpoint.
func (s *Server) WithMetrics(r *metrics.Registry) *Server {
	s.reg = r
	return s
}

// WithMetricsCollector registers a callback that refreshes gauges (for example
// outbox queue depth) before each scrape. It must return quickly and must not
// include secrets in label values.
func (s *Server) WithMetricsCollector(fn func(ctx context.Context, r *metrics.Registry)) *Server {
	s.metricsCollector = fn
	return s
}

// recordHTTPMetrics is called from the request middleware with the response
// status. The route template keeps cardinality bounded.
func (s *Server) recordHTTPMetrics(r *http.Request, status int, d time.Duration) {
	if s.reg == nil {
		return
	}
	labels := map[string]string{
		"method": normalizeMethod(r.Method),
		"route":  routeLabel(r.URL.Path),
		"status": strconv.Itoa(status),
	}
	s.reg.Inc(metricHTTPRequests, labels)
	s.reg.Observe(metricHTTPDuration, d.Seconds(), map[string]string{
		"route":  labels["route"],
		"method": labels["method"],
	}, metrics.DefaultBuckets)
}

func normalizeMethod(m string) string {
	switch m {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions:
		return m
	default:
		return "OTHER"
	}
}

// knownActions bounds the action segment of /api/<resource>/{id}/<action>
// routes. Anything else collapses to "{action}" so cardinality stays finite.
var knownActions = map[string]bool{
	"submit": true, "publish": true, "approve": true, "reject": true, "move": true,
	"consent": true, "withdraw": true, "ai-draft": true, "review": true, "execute": true,
	"complete": true, "accept": true, "decline": true, "send": true, "revoke": true,
	"requeue": true, "suspend": true, "reactivate": true, "close": true,
	"usage": true, "quota": true, "cell": true,
}

// routeLabel maps a request path to a bounded route template, replacing opaque
// identifiers with {id}. Unrecognised shapes collapse to "other".
func routeLabel(path string) string {
	p := strings.TrimPrefix(path, "/api")
	segs := strings.Split(strings.Trim(p, "/"), "/")
	if len(segs) == 0 || segs[0] == "" {
		if path == "/metrics" {
			return "/metrics"
		}
		return "/"
	}
	first := segs[0]
	switch first {
	case "jobs", "applications", "interviews", "evaluations", "offers", "agent-runs", "api-keys":
		if len(segs) == 1 {
			return "/api/" + first
		}
		if len(segs) == 2 {
			return "/api/" + first + "/{id}"
		}
		if len(segs) == 3 {
			action := segs[2]
			if !knownActions[action] {
				action = "{action}"
			}
			return "/api/" + first + "/{id}/" + action
		}
		return "/api/" + first + "/..."
	case "auth":
		if len(segs) == 2 {
			return "/api/auth/" + knownSegment(segs[1], "login", "logout", "session")
		}
		return "/api/auth/other"
	case "platform":
		if len(segs) >= 2 {
			switch segs[1] {
			case "auth":
				return "/api/platform/auth/" + knownSegment(segs[len(segs)-1], "login", "logout", "session")
			case "tenants":
				if len(segs) == 2 {
					return "/api/platform/tenants"
				}
				if len(segs) >= 4 {
					return "/api/platform/tenants/{id}/" + knownSegment(segs[3], "suspend", "reactivate", "close", "usage", "quota", "cell", "assign-cell")
				}
				return "/api/platform/tenants/{id}"
			case "dead-letters":
				if len(segs) >= 4 && segs[3] == "requeue" {
					return "/api/platform/dead-letters/{id}/requeue"
				}
				return "/api/platform/dead-letters"
			}
		}
		return "/api/platform/other"
	case "health", "ready":
		return "/api/" + first
	case "audit", "usage":
		if len(segs) == 1 {
			return "/api/" + first
		}
	}
	if path == "/metrics" {
		return "/metrics"
	}
	if len(segs) == 1 {
		return "/api/" + knownSegment(first, "health", "ready", "oidc", "metrics")
	}
	return "other"
}

func knownSegment(seg string, allowed ...string) string {
	for _, a := range allowed {
		if seg == a {
			return seg
		}
	}
	return "{segment}"
}

// handleMetrics serves the Prometheus exposition text. See the file comment for
// the authentication modes.
func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	if !s.metricsAuthorized(r) {
		writeError(w, apperr.Unauthenticated("metrics endpoint requires authentication"))
		return
	}
	if s.reg == nil {
		http.Error(w, "metrics not enabled", http.StatusNotFound)
		return
	}
	if s.metricsCollector != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		s.metricsCollector(ctx, s.reg)
		cancel()
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	body := &strings.Builder{}
	s.reg.WritePrometheus(body)
	_, _ = w.Write([]byte(body.String()))
}

// metricsAuthorized implements the two scrape authentication modes.
func (s *Server) metricsAuthorized(r *http.Request) bool {
	if token := os.Getenv("METRICS_TOKEN"); token != "" {
		auth := r.Header.Get("Authorization")
		const prefix = "Bearer "
		if !strings.HasPrefix(auth, prefix) {
			return false
		}
		presented := strings.TrimSpace(strings.TrimPrefix(auth, prefix))
		return subtle.ConstantTimeCompare([]byte(presented), []byte(token)) == 1
	}
	// No token configured: require a platform admin session. A Tenant session
	// cookie is not accepted.
	cookie, err := r.Cookie("ios_platform_session")
	if err != nil || cookie.Value == "" {
		return false
	}
	p, err := s.ident.AuthenticatePlatform(r.Context(), cookie.Value)
	if err != nil {
		return false
	}
	return p.PlatformAdmin
}
