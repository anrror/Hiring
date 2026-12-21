package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthAndReadiness(t *testing.T) {
	h := newHarness(t)
	// Health is liveness only: always OK.
	w, data := h.call(http.MethodGet, "/api/health", "", nil)
	if w.Code != http.StatusOK || data["ok"] != true {
		t.Fatalf("health = %d %v", w.Code, data)
	}
	// Default (in-memory) readiness is OK.
	w, data = h.call(http.MethodGet, "/api/ready", "", nil)
	if w.Code != http.StatusOK || data["ok"] != true {
		t.Fatalf("ready = %d %v", w.Code, data)
	}
	// A failing dependency makes readiness 503 with a stable code.
	h = newHarness(t)
	h.srv.WithReadiness(func(context.Context) error { return context.Canceled })
	w, data = h.call(http.MethodGet, "/api/ready", "", nil)
	if w.Code != http.StatusServiceUnavailable || data["ok"] != false || data["code"] != "NOT_READY" {
		t.Fatalf("unready = %d %v", w.Code, data)
	}
	if data["dependency"] != "database" {
		t.Fatalf("dependency = %v", data["dependency"])
	}
	// Health still reports OK while not ready (liveness != readiness).
	if w, _ := h.call(http.MethodGet, "/api/health", "", nil); w.Code != http.StatusOK {
		t.Fatalf("health while unready = %d", w.Code)
	}
}

func TestReadinessReportsRuntimeInfo(t *testing.T) {
	h := newHarness(t)
	h.srv.WithRuntimeInfo(func() map[string]any { return map[string]any{"mode": "postgres-durable"} })
	w, data := h.call(http.MethodGet, "/api/ready", "", nil)
	if w.Code != http.StatusOK || data["mode"] != "postgres-durable" {
		t.Fatalf("ready = %d %v", w.Code, data)
	}
	// Non-GET is rejected on ready.
	if w, _ := h.call(http.MethodPost, "/api/ready", "", nil); w.Code == http.StatusOK {
		t.Fatal("POST /api/ready accepted")
	}
}

func TestRequestIDHeader(t *testing.T) {
	h := newHarness(t)
	// Server generates an id when the client sends none.
	w, _ := h.call(http.MethodGet, "/api/health", "", nil)
	if w.Header().Get("X-Request-Id") == "" {
		t.Fatal("missing request id")
	}
	// A safe client id is echoed for end-to-end correlation.
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Header.Set("X-Request-Id", "client-req-123")
	rec := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rec, req)
	if got := rec.Header().Get("X-Request-Id"); got != "client-req-123" {
		t.Fatalf("request id = %q", got)
	}
	// An unsafe id (newline/spaces/too long) is replaced, preventing log injection.
	for _, bad := range []string{"bad id", "x\r\ninjected: yes", string(make([]byte, 100)), "semi;colon"} {
		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		req.Header.Set("X-Request-Id", bad)
		rec := httptest.NewRecorder()
		h.srv.Handler().ServeHTTP(rec, req)
		got := rec.Header().Get("X-Request-Id")
		if got == bad || got == "" {
			t.Fatalf("unsafe request id %q -> %q", bad, got)
		}
	}
}

// TestSensitiveHeadersAreClassified keeps the logging privacy contract: the
// headers below must never be written to logs by any adapter.
func TestSensitiveHeadersAreClassified(t *testing.T) {
	for _, name := range []string{"Authorization", "Cookie", "Set-Cookie", "Proxy-Authorization", "X-Api-Key"} {
		if !isSensitiveHeader(name) {
			t.Errorf("%s must be treated as sensitive", name)
		}
	}
	for _, name := range []string{"Content-Type", "X-Request-Id", "Accept", "User-Agent"} {
		if isSensitiveHeader(name) {
			t.Errorf("%s should not be classified sensitive", name)
		}
	}
}

func TestPanicIsRecoveredAs500(t *testing.T) {
	h := newHarness(t)
	// A handler that panics after no write must produce a JSON 500, not a crash,
	// and keep the process able to serve the next request.
	mux := http.NewServeMux()
	mux.HandleFunc("/boom", func(http.ResponseWriter, *http.Request) { panic("boom") })
	wrapped := h.srv.withRequestContext(mux)
	req := httptest.NewRequest(http.MethodGet, "/boom", nil)
	rec := httptest.NewRecorder()
	wrapped.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("panic status = %d, want 500", rec.Code)
	}
	if rec.Header().Get("X-Request-Id") == "" {
		t.Fatal("panic response lacks request id")
	}
	// The stack must not leak to the client.
	if body := rec.Body.String(); contains(body, "panic") || contains(body, ".go:") {
		t.Fatalf("panic details leaked: %s", body)
	}
	// Subsequent requests still work.
	if w, _ := h.call(http.MethodGet, "/api/health", "", nil); w.Code != http.StatusOK {
		t.Fatalf("server unhealthy after panic: %d", w.Code)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
