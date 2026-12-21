package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
)

// rawLogin posts a login request without the harness auto-password helper, so
// the test can supply or omit the MFA code and inspect status/cookie directly.
func (h *harness) rawLogin(email, password, tenantID, code string) *httptest.ResponseRecorder {
	h.t.Helper()
	body := map[string]any{"email": email, "password": password, "tenant_id": tenantID}
	if code != "" {
		body["mfa_code"] = code
	}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(w, req)
	return w
}

// loginWithCode logs in with an MFA code and returns the session token.
func (h *harness) loginWithCode(email, password, tenantID, code string) string {
	h.t.Helper()
	w := h.rawLogin(email, password, tenantID, code)
	if w.Code != http.StatusOK {
		h.t.Fatalf("login with code %s: %d %s", email, w.Code, w.Body.String())
	}
	var data map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &data)
	token, _ := data["token"].(string)
	if token == "" {
		h.t.Fatalf("login with code %s: empty token", email)
	}
	return token
}
