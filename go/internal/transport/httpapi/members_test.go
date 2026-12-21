package httpapi

import (
	"context"
	"net/http"
	"testing"
)

func TestMembersOverHTTP(t *testing.T) {
	h := newHarness(t)
	admin := h.login("admin@example.com", "tnt_a")
	// Empty team has just the bootstrap admin.
	w, data := h.call(http.MethodGet, "/api/members", admin, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list members: %d %s", w.Code, w.Body.String())
	}
	members, _ := data["members"].([]any)
	if len(members) != 1 {
		t.Fatalf("members = %d, want 1", len(members))
	}
	// Add a recruiter. The response never contains a password hash.
	w, created := h.call(http.MethodPost, "/api/members", admin, map[string]any{
		"email": "rec@example.com", "name": "Rec", "password": "secret123", "role": "recruiter",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create member: %d %s", w.Code, w.Body.String())
	}
	if _, leaked := created["password"]; leaked {
		t.Fatal("password echoed in response")
	}
	recUserID, _ := created["id"].(string)
	// Find its membership id.
	w, data = h.call(http.MethodGet, "/api/members", admin, nil)
	members, _ = data["members"].([]any)
	var recMembership string
	for _, raw := range members {
		m := raw.(map[string]any)
		if m["user_id"] == recUserID {
			recMembership, _ = m["membership_id"].(string)
		}
	}
	if recMembership == "" {
		t.Fatalf("new membership not found: %v", members)
	}
	// The new recruiter can log in.
	rec := h.login("rec@example.com", "tnt_a")
	// A recruiter cannot add members.
	w, _ = h.call(http.MethodPost, "/api/members", rec, map[string]any{
		"email": "x@example.com", "name": "X", "password": "secret123", "role": "interviewer",
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("recruiter create member = %d, want 403", w.Code)
	}
	// A recruiter cannot change roles or deactivate.
	if w, _ := h.call(http.MethodPost, "/api/members/"+recMembership+"/role", rec, map[string]any{"role": "interviewer"}); w.Code != http.StatusForbidden {
		t.Fatalf("recruiter change role = %d, want 403", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/members/"+recMembership+"/deactivate", rec, map[string]any{}); w.Code != http.StatusForbidden {
		t.Fatalf("recruiter deactivate = %d, want 403", w.Code)
	}
	// Admin changes the role to interviewer; the next request reflects the new
	// role (the recruiter can no longer write jobs? it still can; just assert
	// the session response and that role change succeeded).
	w, data = h.call(http.MethodPost, "/api/members/"+recMembership+"/role", admin, map[string]any{"role": "interviewer"})
	if w.Code != http.StatusOK {
		t.Fatalf("change role: %d %s", w.Code, w.Body.String())
	}
	if data["role"] != "interviewer" {
		t.Fatalf("role = %v", data["role"])
	}
	// Deactivate: the member's existing session stops working immediately.
	w, data = h.call(http.MethodPost, "/api/members/"+recMembership+"/deactivate", admin, map[string]any{})
	if w.Code != http.StatusOK {
		t.Fatalf("deactivate: %d %s", w.Code, w.Body.String())
	}
	if data["active"] != false {
		t.Fatalf("deactivated member active=%v", data["active"])
	}
	if w, _ := h.call(http.MethodGet, "/api/jobs", rec, nil); w.Code != http.StatusUnauthorized && w.Code != http.StatusForbidden {
		t.Fatalf("deactivated member still authenticates: %d", w.Code)
	}
	// Reactivate: new login works again.
	if w, _ := h.call(http.MethodPost, "/api/members/"+recMembership+"/reactivate", admin, map[string]any{}); w.Code != http.StatusOK {
		t.Fatalf("reactivate: %d %s", w.Code, w.Body.String())
	}
	if _, err := h.ident.Login(context.Background(), "rec@example.com", "secret123", "tnt_a"); err != nil {
		t.Fatalf("login after reactivate: %v", err)
	}
	_ = admin
	// Machine API keys cannot reach the members endpoint at all.
	key, err := h.ident.CreateAPIKey(serverAdminCtx(), "read", []string{"jobs:read"}, 3600*1e9)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := h.callWith(http.MethodGet, "/api/members", "", key.RawKey, nil); w.Code != http.StatusForbidden {
		t.Fatalf("machine list members = %d, want 403", w.Code)
	}
}
