package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	identitymem "github.com/anrror/Hiring/go/internal/identity/adapters/memory"
	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	"github.com/anrror/Hiring/go/internal/platform/clock"
)

// TestLoginThrottleOverHTTP verifies repeated failed logins return 429 with a
// stable code and retry hint, and that the correct password is also refused
// while locked (no brute-force bypass).
func TestLoginThrottleOverHTTP(t *testing.T) {
	h := newHarness(t)
	// Rebuild the method on the harness server with a throttle configured.
	svc := identityapp.NewService(identitymem.NewStore(), identityapp.SimpleHasher{}, clock.System{}).
		WithLoginThrottle(identityapp.NewMemoryThrottle(2, 15*time.Minute, 10*time.Minute))
	ctx := context.Background()
	if _, err := svc.BootstrapTenant(ctx, identityapp.BootstrapRequest{
		TenantID: "tnt_a", Email: "user@example.com", Name: "User", Password: "secret123",
	}); err != nil {
		t.Fatal(err)
	}
	h.ident = svc
	h.srv.ident = svc

	for i := 0; i < 2; i++ {
		w, _ := h.call(http.MethodPost, "/api/auth/login", "", map[string]any{
			"email": "user@example.com", "password": "wrong", "tenant_id": "tnt_a",
		})
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i, w.Code)
		}
	}
	// The third attempt (even with the right password) is locked.
	w, body := h.call(http.MethodPost, "/api/auth/login", "", map[string]any{
		"email": "user@example.com", "password": "secret123", "tenant_id": "tnt_a",
	})
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("locked login = %d %s, want 429", w.Code, w.Body.String())
	}
	errObj, _ := body["error"].(map[string]any)
	if errObj == nil || errObj["code"] != "TOO_MANY_REQUESTS" {
		t.Fatalf("error body = %s", w.Body.String())
	}
	detail, _ := errObj["detail"].(map[string]any)
	if detail == nil || detail["retry_after_seconds"] == nil {
		t.Fatalf("retry hint missing: %s", w.Body.String())
	}
	// No session cookie is issued while locked.
	for _, c := range w.Result().Cookies() {
		if c.Name == "ios_session" && c.Value != "" {
			t.Fatal("session cookie issued while locked")
		}
	}
}
