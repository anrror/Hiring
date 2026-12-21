package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
)

// Request correlation and panic safety.
//
// Every response carries X-Request-Id so a client-reported failure can be found
// in the server log. The id is generated server-side; a client-supplied value
// is only echoed if it is short and safe (defence against log injection).
const requestIDHeader = "X-Request-Id"

func safeRequestID(value string) bool {
	if len(value) == 0 || len(value) > 64 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

func requestIDFrom(r *http.Request) string {
	if v := strings.TrimSpace(r.Header.Get(requestIDHeader)); safeRequestID(v) {
		return v
	}
	return idgen.New("req")
}

type requestIDKey struct{}

// RequestIDFrom returns the correlation id attached to ctx, if any.
func RequestIDFrom(ctx context.Context) string {
	v, _ := ctx.Value(requestIDKey{}).(string)
	return v
}

// withRequestContext wraps the whole mux: it assigns a request id, recovers
// panics so one bad handler cannot crash the process, and logs method, path,
// status and duration (never bodies, cookies, tokens or candidate data).
func (s *Server) withRequestContext(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		id := requestIDFrom(r)
		w.Header().Set(requestIDHeader, id)
		ctx := context.WithValue(r.Context(), requestIDKey{}, id)
		sr := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			if rec := recover(); rec != nil {
				// Stack traces go to the server log only, never to the client.
				logPanic(id, r, rec)
				if s.reg != nil {
					s.reg.Inc(metricPanics, nil)
				}
				if !sr.wrote {
					writeError(sr, apperr.Internal(nil))
				}
			}
			elapsed := time.Since(start)
			logRequest(id, r, sr.status, elapsed)
			s.recordHTTPMetrics(r, sr.status, elapsed)
		}()
		next.ServeHTTP(sr, r.WithContext(ctx))
	})
}

// statusRecorder captures the status code written by a handler while still
// allowing Flush/Unwrap-aware consumers (net/http uses these for streaming).
type statusRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (s *statusRecorder) WriteHeader(status int) {
	if s.wrote {
		return
	}
	s.wrote = true
	s.status = status
	s.ResponseWriter.WriteHeader(status)
}

func (s *statusRecorder) Write(p []byte) (int, error) {
	if !s.wrote {
		s.wrote = true
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(p)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// handleReady reports whether the process can serve traffic. /api/health is a
// liveness probe (process is up); /api/ready additionally checks required
// dependencies. It returns 503 with a stable code when a dependency is down.
func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	body := map[string]any{"ok": true, "mode": "in-memory"}
	if s.info != nil {
		for k, v := range s.info() {
			body[k] = v
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if s.ready != nil {
		if err := s.ready(ctx); err != nil {
			body["ok"] = false
			body["dependency"] = "database"
			body["code"] = "NOT_READY"
			writeJSON(w, http.StatusServiceUnavailable, body)
			return
		}
		body["database"] = "ok"
	}
	writeJSON(w, http.StatusOK, body)
}

// randomID is kept for future non-request identifiers; crypto/rand failures are
// fatal for identifiers because reusing a value could break correlation.
func randomID(prefix string) string {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		panic("httpapi: entropy unavailable: " + err.Error())
	}
	return prefix + "_" + hex.EncodeToString(buf[:])
}

var _ = debug.Stack
