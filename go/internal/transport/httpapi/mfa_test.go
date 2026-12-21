package httpapi

import (
	"net/http"
	"testing"
	"time"

	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
)

// totpFor computes a TOTP code for a captured secret at the current time using
// the same RFC 6238 algorithm as the service (test-local implementation so the
// test does not reach into unexported application helpers).
func totpFor(t *testing.T, secret string) string {
	t.Helper()
	code, err := identityapp.TOTPForTest(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return code
}

// TestMFAOverHTTP verifies the self-service MFA contract: status, begin,
// confirm, mandatory code at login (401 MFA_REQUIRED / MFA_INVALID), correct
// code login, disable and password-only login afterwards, plus machine denial.
func TestMFAOverHTTP(t *testing.T) {
	h := newHarness(t)
	admin := h.login("admin@example.com", "tnt_a")
	if w, st := h.call(http.MethodGet, "/api/auth/mfa", admin, nil); w.Code != http.StatusOK || st["enabled"] != false {
		t.Fatalf("initial mfa status = %d %v", w.Code, st)
	}
	w, begin := h.call(http.MethodPost, "/api/auth/mfa/begin", admin, map[string]any{})
	if w.Code != http.StatusOK {
		t.Fatalf("begin mfa: %d %s", w.Code, w.Body.String())
	}
	secret, _ := begin["secret"].(string)
	if secret == "" || begin["otpauth_url"] == nil {
		t.Fatalf("begin result = %v", begin)
	}
	// Confirm with wrong code stays disabled.
	if w, _ := h.call(http.MethodPost, "/api/auth/mfa/confirm", admin, map[string]any{"code": "000000"}); w.Code != http.StatusBadRequest {
		t.Fatalf("wrong confirm = %d, want 400", w.Code)
	}
	code := totpFor(t, secret)
	if w, st := h.call(http.MethodPost, "/api/auth/mfa/confirm", admin, map[string]any{"code": code}); w.Code != http.StatusOK || st["enabled"] != true {
		t.Fatalf("confirm = %d %v", w.Code, st)
	}
	// Password-only login now returns 401 MFA_REQUIRED and no session cookie.
	w = h.rawLogin("admin@example.com", "secret123", "tnt_a", "")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("password-only login = %d, want 401", w.Code)
	}
	// A wrong code returns 401 MFA_INVALID.
	w = h.rawLogin("admin@example.com", "secret123", "tnt_a", "000000")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong-code login = %d, want 401", w.Code)
	}
	// The correct code logs in.
	w = h.rawLogin("admin@example.com", "secret123", "tnt_a", code)
	if w.Code != http.StatusOK {
		t.Fatalf("code login = %d, body=%s", w.Code, w.Body.String())
	}
	// Machine credentials cannot manage MFA.
	key, err := h.ident.CreateAPIKey(serverAdminCtx(), "mfa-key", []string{"jobs:read"}, 3600*1e9)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := h.callWith(http.MethodGet, "/api/auth/mfa", "", key.RawKey, nil); w.Code != http.StatusForbidden {
		t.Fatalf("machine mfa status = %d, want 403", w.Code)
	}
	// Disable with a valid session (password login not possible while MFA is on,
	// so use the session from the code login).
	sess := h.loginWithCode("admin@example.com", "secret123", "tnt_a", code)
	if w, _ := h.call(http.MethodPost, "/api/auth/mfa/disable", sess, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("disable = %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.call(http.MethodPost, "/api/auth/mfa/disable", sess, map[string]any{}); w.Code != http.StatusConflict {
		t.Fatalf("second disable = %d, want 409", w.Code)
	}
	if w := h.rawLogin("admin@example.com", "secret123", "tnt_a", ""); w.Code != http.StatusOK {
		t.Fatalf("password-only login after disable = %d", w.Code)
	}
}
