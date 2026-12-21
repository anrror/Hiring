package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/anrror/Hiring/go/internal/platform/metrics"
)

func newMetricsHarness(t *testing.T) (*harness, *metrics.Registry) {
	t.Helper()
	h := newHarness(t)
	reg := metrics.NewRegistry()
	h.srv.WithMetrics(reg)
	return h, reg
}

func TestMetricsAuthModes(t *testing.T) {
	h, reg := newMetricsHarness(t)
	reg.Inc("ios_test_total", nil)

	// No scrape credential: rejected.
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous metrics = %d, want 401", rec.Code)
	}
	// A tenant session is not a platform session.
	token := h.login("admin@example.com", "tnt_a")
	req = httptest.NewRequest(http.MethodGet, "/metrics", nil)
	req.AddCookie(&http.Cookie{Name: "ios_session", Value: token})
	rec = httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("tenant session metrics = %d, want 401", rec.Code)
	}
	// Platform admin session is accepted when no token is configured.
	h2, _ := platformHarness(t)
	h2.srv.WithMetrics(reg)
	req = httptest.NewRequest(http.MethodGet, "/metrics", nil)
	w, _ := http.MethodGet, 0
	_ = w
	platformCookie := platformCookieToken(t, h2)
	req.AddCookie(&http.Cookie{Name: "ios_platform_session", Value: platformCookie})
	rec = httptest.NewRecorder()
	h2.srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ios_test_total") {
		t.Fatalf("platform metrics = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestMetricsBearerToken(t *testing.T) {
	t.Setenv("METRICS_TOKEN", "scrape-secret-token")
	h, reg := newMetricsHarness(t)
	reg.Inc("ios_bearer_test_total", nil)
	// Wrong or missing token is rejected.
	for _, header := range []string{"", "Bearer wrong", "Basic abc"} {
		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		rec := httptest.NewRecorder()
		h.srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("header %q => %d, want 401", header, rec.Code)
		}
	}
	// The correct bearer token is accepted and the output is Prometheus text.
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	req.Header.Set("Authorization", "Bearer scrape-secret-token")
	rec := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics = %d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("content type = %q", ct)
	}
	if !strings.Contains(rec.Body.String(), "ios_bearer_test_total") {
		t.Fatalf("metric missing: %s", rec.Body.String())
	}
}

func TestHTTPMetricsRecordedAndBoundedRoutes(t *testing.T) {
	h, _ := newMetricsHarness(t)
	h.call(http.MethodGet, "/api/health", "", nil)
	// A 404 for an unknown path must be recorded under a bounded label.
	h.call(http.MethodGet, "/api/does-not-exist/abc123/def456", "", nil)

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	// Authenticate via platform session.
	pid := platformToken(t, h)
	req.AddCookie(&http.Cookie{Name: "ios_platform_session", Value: pid})
	rec := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `route="/api/health"`) {
		t.Fatalf("health route missing: %s", body)
	}
	// Opaque path ids must never appear in labels.
	if strings.Contains(body, "abc123") {
		t.Fatalf("unbounded path label leaked into metrics: %s", body)
	}
	if !strings.Contains(body, "ios_http_request_duration_seconds_count") {
		t.Fatalf("histogram missing: %s", body)
	}
}

func TestRouteLabelBounded(t *testing.T) {
	cases := map[string]string{
		"/api/jobs":                            "/api/jobs",
		"/api/jobs/job_123":                    "/api/jobs/{id}",
		"/api/jobs/job_123/approve":            "/api/jobs/{id}/approve",
		"/api/agent-runs/run_1/execute":        "/api/agent-runs/{id}/execute",
		"/api/platform/tenants":                "/api/platform/tenants",
		"/api/platform/tenants/t1/suspend":     "/api/platform/tenants/{id}/suspend",
		"/api/platform/dead-letters":           "/api/platform/dead-letters",
		"/api/platform/dead-letters/a/requeue": "/api/platform/dead-letters/{id}/requeue",
		"/api/auth/login":                      "/api/auth/login",
		"/api/health":                          "/api/health",
		"/api/unknown":                         "/api/{segment}",
		"/api/jobs/a/weird-custom-action":      "/api/jobs/{id}/{action}",
	}
	for in, want := range cases {
		if got := routeLabel(in); got != want {
			t.Errorf("routeLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

// platformToken logs in a platform admin on the harness and returns the cookie.
func platformToken(t *testing.T, h *harness) string {
	t.Helper()
	if _, err := h.ident.BootstrapPlatformAdmin(context.Background(), "metrics-ops@example.com", "Ops", "secret123"); err != nil {
		t.Logf("platform bootstrap (may exist): %v", err)
	}
	w, data := h.call(http.MethodPost, "/api/platform/auth/login", "", map[string]any{
		"email": "metrics-ops@example.com", "password": "secret123",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("platform login: %d %s", w.Code, w.Body.String())
	}
	tok, _ := data["token"].(string)
	return tok
}

// platformCookieToken is an alias kept for readability above.
func platformCookieToken(t *testing.T, h *harness) string { return platformToken(t, h) }

func TestMetricsDoesNotLeakSecrets(t *testing.T) {
	// The scrape output should never contain auth material from request headers.
	t.Setenv("METRICS_TOKEN", "scrape-secret-token")
	h, reg := newMetricsHarness(t)
	reg.Inc("ios_x_total", nil)
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Header.Set("Authorization", "Bearer some-api-key")
	h.srv.Handler().ServeHTTP(httptest.NewRecorder(), req)
	req = httptest.NewRequest(http.MethodGet, "/metrics", nil)
	req.Header.Set("Authorization", "Bearer scrape-secret-token")
	rec := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), "some-api-key") || strings.Contains(rec.Body.String(), "scrape-secret-token") {
		t.Fatalf("secret leaked into metrics: %s", rec.Body.String())
	}
	_ = os.Getenv
}
