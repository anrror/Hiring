package httpapi

import (
	"log"
	"net/http"
	"runtime/debug"
	"strings"
)

// logRequest emits one structured-ish access log line. Privacy: only method,
// path (no query string, which may contain tokens), status, duration and
// request id are logged. Bodies, headers and cookies are never logged.
func logRequest(id string, r *http.Request, status int, d interface{ Seconds() float64 }) {
	// Normalize the path: strip query. A path can still carry an id, which is an
	// opaque identifier, not candidate content.
	path := r.URL.Path
	log.Printf("http request id=%s method=%s path=%s status=%d duration_ms=%.1f",
		id, r.Method, path, status, d.Seconds()*1000)
}

// logPanic records a recovered panic with the stack for operators. The stack
// is never returned to the client. It goes only to the server log.
func logPanic(id string, r *http.Request, rec any) {
	stack := debug.Stack()
	// Keep the log useful but bounded: a stack trace is usually a few KB.
	if len(stack) > 8<<10 {
		stack = stack[:8<<10]
	}
	log.Printf("http panic recovered id=%s method=%s path=%s panic=%v stack=%s",
		id, r.Method, r.URL.Path, rec, string(stack))
}

// isSensitiveHeader reports header names that must never be logged. Kept for
// future structured logging adapters and covered by tests.
func isSensitiveHeader(name string) bool {
	switch strings.ToLower(name) {
	case "authorization", "cookie", "set-cookie", "proxy-authorization", "x-api-key":
		return true
	}
	return false
}
