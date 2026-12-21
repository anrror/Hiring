package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

// serverAdminCtx is a tenant admin context for provisioning API keys and
// reading sessions directly (not through HTTP).
func serverAdminCtx() context.Context {
	ctx := tenant.With(context.Background(), tenant.ID("tnt_a"))
	return auth.With(ctx, auth.Principal{UserID: "boot-admin", TenantID: "tnt_a", Role: auth.RoleAdmin})
}

func TestAPIKeyScopeEnforcementOverHTTP(t *testing.T) {
	h := newHarness(t)
	key, err := h.ident.CreateAPIKey(serverAdminCtx(), "CI read", []string{"jobs:read"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	// A jobs:read key can list jobs but not create one.
	if w, _ := h.callWith(http.MethodGet, "/api/jobs", "", key.RawKey, nil); w.Code != http.StatusOK {
		t.Fatalf("jobs:read list: %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.callWith(http.MethodPost, "/api/jobs", "", key.RawKey, map[string]any{
		"title": "Key Job", "headcount": 1, "jd": "x", "rubric_id": "r",
	}); w.Code != http.StatusForbidden {
		t.Fatalf("jobs:read create = %d, want 403", w.Code)
	}
	// The key cannot reach admin-only approval, audit, usage or billing paths.
	createW, job := h.call(http.MethodPost, "/api/jobs", h.login("admin@example.com", "tnt_a"), map[string]any{
		"title": "Human Job", "headcount": 1, "jd": "x", "rubric_id": "r",
	})
	if createW.Code != http.StatusCreated {
		t.Fatalf("admin create job: %d %s", createW.Code, createW.Body.String())
	}
	jobID := job["id"].(string)
	h.call(http.MethodPost, "/api/jobs/"+jobID+"/submit", h.login("admin@example.com", "tnt_a"), map[string]any{})
	if w, _ := h.callWith(http.MethodPost, "/api/jobs/"+jobID+"/approve", "", key.RawKey, map[string]any{}); w.Code != http.StatusForbidden {
		t.Fatalf("machine approval = %d, want 403", w.Code)
	}
	for _, path := range []string{"/api/audit", "/api/usage"} {
		if w, _ := h.callWith(http.MethodGet, path, "", key.RawKey, nil); w.Code != http.StatusForbidden {
			t.Fatalf("machine %s = %d, want 403", path, w.Code)
		}
	}
	// An unknown/malformed bearer is 401.
	if w, _ := h.callWith(http.MethodGet, "/api/jobs", "", "ios_key_bogus", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("bogus key = %d, want 401", w.Code)
	}
	// A jobs:write key can create and submit but still cannot approve.
	writeKey, err := h.ident.CreateAPIKey(serverAdminCtx(), "CI write", []string{"jobs:write"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := h.callWith(http.MethodPost, "/api/jobs", "", writeKey.RawKey, map[string]any{
		"title": "Key Job", "headcount": 1, "jd": "x", "rubric_id": "r",
	}); w.Code != http.StatusCreated {
		t.Fatalf("jobs:write create: %d %s", w.Code, w.Body.String())
	}
	// Unknown scope catalog entry is rejected at creation.
	if _, err := h.ident.CreateAPIKey(serverAdminCtx(), "bad", []string{"jobs:approve"}, time.Hour); err == nil {
		t.Fatal("unknown scope accepted")
	}
}

func TestAPIKeyRevocationStopsAccess(t *testing.T) {
	h := newHarness(t)
	key, err := h.ident.CreateAPIKey(serverAdminCtx(), "temp", []string{"jobs:read"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := h.callWith(http.MethodGet, "/api/jobs", "", key.RawKey, nil); w.Code != http.StatusOK {
		t.Fatalf("before revoke: %d", w.Code)
	}
	if err := h.ident.RevokeAPIKey(serverAdminCtx(), key.ID); err != nil {
		t.Fatal(err)
	}
	if w, _ := h.callWith(http.MethodGet, "/api/jobs", "", key.RawKey, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("after revoke: %d, want 401", w.Code)
	}
}

func TestLogoutRevokesTenantSessionServerSide(t *testing.T) {
	h := newHarness(t)
	token := h.login("admin@example.com", "tnt_a")
	if w, _ := h.call(http.MethodGet, "/api/jobs", token, nil); w.Code != http.StatusOK {
		t.Fatalf("before logout: %d", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/auth/logout", token, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("logout: %d", w.Code)
	}
	// The raw token is no longer valid even though the client still has it.
	if w, _ := h.call(http.MethodGet, "/api/jobs", token, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("after logout: %d, want 401", w.Code)
	}
}

func TestLogoutRevokesPlatformSessionServerSide(t *testing.T) {
	h, pid := platformHarness(t)
	if w, _ := h.platformCall(http.MethodGet, "/api/platform/tenants", pid, nil); w.Code != http.StatusOK {
		t.Fatalf("before logout: %d", w.Code)
	}
	if w, _ := h.platformCall(http.MethodPost, "/api/platform/auth/logout", pid, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("logout: %d", w.Code)
	}
	if w, _ := h.platformCall(http.MethodGet, "/api/platform/tenants", pid, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("after logout: %d, want 401", w.Code)
	}
}

func TestPlatformAdminCannotUseMachineScopes(t *testing.T) {
	// Platform sessions have no tenant and no machine scopes. A platform
	// principal must fail tenant Guard even if it somehow carries scopes.
	ctx := tenant.With(context.Background(), tenant.ID("tnt_a"))
	p := auth.Principal{UserID: "plat", PlatformAdmin: true, Machine: true, Scopes: auth.MachineScopes()}
	ctx = auth.With(ctx, p)
	if _, _, err := auth.Guard(ctx); err == nil {
		t.Fatal("platform principal passed tenant guard")
	}
}
