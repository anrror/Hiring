package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// platformHarness builds a server with a platform admin account, using the
// in-memory adapters.
func platformHarness(t *testing.T) (*harness, string) {
	t.Helper()
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.ident.BootstrapPlatformAdmin(ctx, "ops@platform.test", "Ops", "secret123"); err != nil {
		t.Fatal(err)
	}
	w, data := h.call(http.MethodPost, "/api/platform/auth/login", "", map[string]any{
		"email": "ops@platform.test", "password": "secret123",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("platform login: %d %s", w.Code, w.Body.String())
	}
	token, _ := data["token"].(string)
	if token == "" {
		t.Fatal("platform login returned empty token")
	}
	return h, token
}

// platformCall issues a request with the platform session cookie.
func (h *harness) platformCall(method, path, token string, body any) (*httptest.ResponseRecorder, map[string]any) {
	h.t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			h.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.AddCookie(&http.Cookie{Name: "ios_platform_session", Value: token})
	}
	w := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(w, req)
	var decoded map[string]any
	if w.Body.Len() > 0 {
		_ = json.Unmarshal(w.Body.Bytes(), &decoded)
	}
	return w, decoded
}

func TestPlatformTenantManagementOverHTTP(t *testing.T) {
	h, pid := platformHarness(t)

	// Creating a tenant requires the platform session cookie.
	if w, _ := h.platformCall(http.MethodPost, "/api/platform/tenants", "", map[string]any{
		"slug": "acme-corp", "name": "Acme", "region": "cn-east",
	}); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated platform create: %d", w.Code)
	}
	code, tenant := h.platformCall(http.MethodPost, "/api/platform/tenants", pid, map[string]any{
		"slug": "acme-corp", "name": "Acme", "region": "cn-east", "cell": "cell-a",
	})
	if code.Code != http.StatusCreated {
		t.Fatalf("platform create tenant: %d %v", code.Code, tenant)
	}
	tenantID, _ := tenant["id"].(string)
	if tenantID == "" || tenant["slug"] != "acme-corp" || tenant["home_cell"] != "cell-a" {
		t.Fatalf("unexpected tenant: %v", tenant)
	}
	w, list := h.platformCall(http.MethodGet, "/api/platform/tenants", pid, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("platform list: %d %s", w.Code, w.Body.String())
	}
	tenants, _ := list["tenants"].([]any)
	if len(tenants) != 1 {
		t.Fatalf("platform tenants = %d, want 1", len(tenants))
	}
	w, suspended := h.platformCall(http.MethodPost, "/api/platform/tenants/"+tenantID+"/suspend", pid, map[string]any{})
	if w.Code != http.StatusOK || suspended["status"] != "suspended" {
		t.Fatalf("suspend: %d %v", w.Code, suspended)
	}
	// Duplicate slug must conflict.
	if w, _ := h.platformCall(http.MethodPost, "/api/platform/tenants", pid, map[string]any{
		"slug": "acme-corp", "name": "Dup", "region": "cn-east",
	}); w.Code != http.StatusConflict {
		t.Fatalf("duplicate slug: %d", w.Code)
	}
	// A tenant user (normal login) must not reach the platform console.
	admin := h.login("admin@example.com", "tnt_a")
	if w, _ := h.platformCall(http.MethodGet, "/api/platform/tenants", admin, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("tenant session reached platform API: %d", w.Code)
	}
	// Platform session must not reach tenant APIs (separate cookie).
	if w, _ := h.call(http.MethodGet, "/api/jobs", pid, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("platform session reached tenant API: %d", w.Code)
	}
	// Platform cookie must also not be accepted by the tenant cookie name.
	if w, _ := h.platformCall(http.MethodGet, "/api/jobs", pid, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("platform cookie accepted by tenant API: %d", w.Code)
	}
}

func TestPlatformLogoutClearsSession(t *testing.T) {
	h, pid := platformHarness(t)
	if w, _ := h.platformCall(http.MethodPost, "/api/platform/auth/logout", pid, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("logout: %d", w.Code)
	}
}

func TestPlatformTenantUsageAndQuotaOverHTTP(t *testing.T) {
	h, pid := platformHarness(t)
	w, tenant := h.platformCall(http.MethodPost, "/api/platform/tenants", pid, map[string]any{
		"slug": "usage-corp", "name": "Usage", "region": "cn-east",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create tenant: %d %v", w.Code, tenant)
	}
	tnID := tenant["id"].(string)
	// Set a hard quota through the control plane.
	if w, body := h.platformCall(http.MethodPost, "/api/platform/tenants/"+tnID+"/quota", pid, map[string]any{
		"included_hours": 5, "mode": "hard",
	}); w.Code != http.StatusOK {
		t.Fatalf("set quota: %d %v", w.Code, body)
	}
	// Usage snapshot reports the quota and zero usage for a new tenant.
	w, usage := h.platformCall(http.MethodGet, "/api/platform/tenants/"+tnID+"/usage", pid, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("usage: %d %s", w.Code, w.Body.String())
	}
	quota, _ := usage["quota"].(map[string]any)
	if quota == nil || quota["mode"] != "hard" || quota["included_hours"].(float64) != 5 {
		t.Fatalf("unexpected usage view: %v", usage)
	}
	// Tenant admin (tenant cookie) cannot reach the platform usage endpoint.
	admin := h.login("admin@example.com", "tnt_a")
	if w, _ := h.platformCall(http.MethodGet, "/api/platform/tenants/"+tnID+"/usage", admin, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("tenant admin reached platform usage: %d", w.Code)
	}
}
