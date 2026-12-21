package httpapi

import (
	"net/http"
	"testing"
)

func TestAPIKeyManagementOverHTTP(t *testing.T) {
	h := newHarness(t)
	admin := h.login("admin@example.com", "tnt_a")

	// List exposes the scope catalog and no raw material.
	w, list := h.call(http.MethodGet, "/api/api-keys", admin, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list keys: %d %s", w.Code, w.Body.String())
	}
	if _, ok := list["scopes"].([]any); !ok {
		t.Fatalf("scope catalog missing: %v", list)
	}
	// Create a key; the raw key is returned once.
	w, created := h.call(http.MethodPost, "/api/api-keys", admin, map[string]any{
		"name": "CI", "scopes": []string{"jobs:read"}, "ttl_hours": 1,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create key: %d %s", w.Code, w.Body.String())
	}
	raw, _ := created["raw_key"].(string)
	id, _ := created["id"].(string)
	if raw == "" || id == "" {
		t.Fatalf("unexpected create result: %v", created)
	}
	// Listing must not contain the raw key or the hash.
	w, list = h.call(http.MethodGet, "/api/api-keys", admin, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list after create: %d", w.Code)
	}
	body := w.Body.String()
	if containsString(body, raw) {
		t.Fatal("listing leaked the raw API key")
	}
	keys, _ := list["api_keys"].([]any)
	if len(keys) != 1 {
		t.Fatalf("api_keys = %d, want 1", len(keys))
	}
	// The key works for a permitted endpoint before revocation.
	if w, _ := h.callWith(http.MethodGet, "/api/jobs", "", raw, nil); w.Code != http.StatusOK {
		t.Fatalf("key list jobs: %d", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/api-keys/"+id+"/revoke", admin, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", w.Code, w.Body.String())
	}
	if w, _ := h.callWith(http.MethodGet, "/api/jobs", "", raw, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("revoked key jobs: %d, want 401", w.Code)
	}
	// Unknown scope and invalid ttl are rejected.
	if w, _ := h.call(http.MethodPost, "/api/api-keys", admin, map[string]any{
		"name": "Bad", "scopes": []string{"jobs:approve"}, "ttl_hours": 1,
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown scope: %d", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/api-keys", admin, map[string]any{
		"name": "BadTTL", "scopes": []string{"jobs:read"}, "ttl_hours": 1000000,
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid ttl: %d", w.Code)
	}
	// A recruiter cannot manage keys.
	rec := h.login("admin@example.com", "tnt_a")
	h.createRecruiter("recruiter-keys@example.com")
	rec = h.login("recruiter-keys@example.com", "tnt_a")
	if w, _ := h.call(http.MethodGet, "/api/api-keys", rec, nil); w.Code != http.StatusForbidden {
		t.Fatalf("recruiter list keys: %d, want 403", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/api-keys", rec, map[string]any{
		"name": "Nope", "scopes": []string{"jobs:read"}, "ttl_hours": 1,
	}); w.Code != http.StatusForbidden {
		t.Fatalf("recruiter create key: %d, want 403", w.Code)
	}
}

func containsString(haystack, needle string) bool {
	if needle == "" {
		return false
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
