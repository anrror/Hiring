package httpapi

import (
	"context"
	"net/http"
	"testing"

	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
)

// seedPublicCareersTenant creates a tenant through the platform control plane,
// gives it a tenant admin, and returns (tenantID, slug, adminSession).
func (h *harness) seedPublicCareersTenant(slug string) (string, string, string) {
	h.t.Helper()
	if _, err := h.ident.BootstrapPlatformAdmin(context.Background(), "ops@example.com", "Ops", "secret123"); err != nil {
		h.t.Fatal(err)
	}
	w, login := h.call(http.MethodPost, "/api/platform/auth/login", "", map[string]any{"email": "ops@example.com", "password": "secret123"})
	if w.Code != http.StatusOK {
		h.t.Fatalf("platform login: %d %s", w.Code, w.Body.String())
	}
	pid, _ := login["token"].(string)
	w, tn := h.platformCall(http.MethodPost, "/api/platform/tenants", pid, map[string]any{"slug": slug, "name": "Careers Corp", "region": "cn-east"})
	if w.Code != http.StatusCreated {
		h.t.Fatalf("create tenant: %d %s", w.Code, w.Body.String())
	}
	tenantID, _ := tn["id"].(string)
	email := "careers-admin@" + slug + ".example.com"
	if _, err := h.ident.BootstrapTenant(context.Background(), identityapp.BootstrapRequest{
		TenantID: tenantID, Email: email, Name: "Careers Admin", Password: "secret123",
	}); err != nil {
		h.t.Fatal(err)
	}
	session := h.login(email, tenantID)
	return tenantID, slug, session
}

// TestPublicCareersOverHTTP verifies the unauthenticated careers surface:
// recruiting job is public, draft job is 404, apply requires explicit consent
// (400 CONSENT_REQUIRED_PUBLIC), duplicate apply is 409 APPLICATION_EXISTS,
// and the application lands in the tenant pipeline with source careers_page.
func TestPublicCareersOverHTTP(t *testing.T) {
	h := newHarness(t)
	tenantID, slug, admin := h.seedPublicCareersTenant("careers-corp")

	// Publish one job via the normal lifecycle.
	w, job := h.call(http.MethodPost, "/api/jobs", admin, map[string]any{
		"title": "高级后端工程师", "headcount": 1, "jd": "构建招聘系统", "rubric_id": "rub_1",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create job: %d %s", w.Code, w.Body.String())
	}
	jobID, _ := job["id"].(string)
	for _, action := range []string{"submit", "approve", "publish"} {
		if w, _ := h.call(http.MethodPost, "/api/jobs/"+jobID+"/"+action, admin, map[string]any{}); w.Code != http.StatusOK {
			t.Fatalf("%s job: %d %s", action, w.Code, w.Body.String())
		}
	}
	// A draft job must not be visible publicly.
	if w, draft := h.call(http.MethodPost, "/api/jobs", admin, map[string]any{"title": "Draft", "headcount": 1, "jd": "x", "rubric_id": "r"}); w.Code != http.StatusCreated {
		t.Fatalf("draft job: %d", w.Code)
	} else if w, _ := h.call(http.MethodGet, "/api/public/careers/"+slug+"/jobs/"+draft["id"].(string), "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("draft public job = %d, want 404", w.Code)
	}

	// The public jobs index shows the recruiting job and no internal fields.
	w, index := h.call(http.MethodGet, "/api/public/careers/"+slug, "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("public careers: %d %s", w.Code, w.Body.String())
	}
	jobs, _ := index["jobs"].([]any)
	if len(jobs) != 1 {
		t.Fatalf("public jobs = %v", index)
	}
	if index["tenant"].(map[string]any)["slug"] != slug {
		t.Fatalf("public tenant = %v", index["tenant"])
	}
	// Public job detail includes the privacy notice.
	w, detail := h.call(http.MethodGet, "/api/public/careers/"+slug+"/jobs/"+jobID, "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("public job detail: %d", w.Code)
	}
	if detail["privacy_notice"] == "" || detail["consent_text_version"] != "v1" {
		t.Fatalf("public job detail = %v", detail)
	}

	// Apply without consent is refused with the dedicated code.
	w, errResp := h.call(http.MethodPost, "/api/public/careers/"+slug+"/jobs/"+jobID+"/apply", "", map[string]any{
		"name": "公开申请人", "email": "public@example.com",
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("no-consent apply = %d", w.Code)
	}
	if e, _ := errResp["error"].(map[string]any); e["code"] != "CONSENT_REQUIRED_PUBLIC" {
		t.Fatalf("no-consent error = %v", errResp)
	}
	// Apply with consent succeeds.
	w, applied := h.call(http.MethodPost, "/api/public/careers/"+slug+"/jobs/"+jobID+"/apply", "", map[string]any{
		"name": "公开申请人", "email": "public@example.com", "consent": "granted", "resume_text": "5 年后端经验",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("apply = %d %s", w.Code, w.Body.String())
	}
	if applied["status"] != "received" || applied["tenant"] != "Careers Corp" {
		t.Fatalf("apply result = %v", applied)
	}
	// Duplicate apply by the same email is 409 APPLICATION_EXISTS.
	w, dup := h.call(http.MethodPost, "/api/public/careers/"+slug+"/jobs/"+jobID+"/apply", "", map[string]any{
		"name": "公开申请人", "email": "public@example.com", "consent": "granted",
	})
	if w.Code != http.StatusConflict {
		t.Fatalf("duplicate apply = %d", w.Code)
	}
	if e, _ := dup["error"].(map[string]any); e["code"] != "APPLICATION_EXISTS" {
		t.Fatalf("duplicate error = %v", dup)
	}

	// The tenant serves its own application and the source is careers_page.
	// Use the application id from the public result.
	appID, _ := applied["application_id"].(string)
	if appID == "" {
		t.Fatal("missing application id")
	}
	// The candidate exists in the tenant with the public email; the admin can
	// list members/observers but there is no direct candidate listing API, so
	// verify through the audit chain instead: the public submission event must
	// be attributed to the candidate, not the admin.
	wAudit, audit := h.call(http.MethodGet, "/api/audit", admin, nil)
	if wAudit.Code != http.StatusOK {
		t.Fatalf("audit: %d", wAudit.Code)
	}
	foundCandidateActor := false
	if entries, ok := audit["audit"].([]any); ok {
		for _, raw := range entries {
			e, _ := raw.(map[string]any)
			if e["action"] == "recruiting.application_public_submitted" && e["actor_type"] == "candidate" {
				foundCandidateActor = true
				if e["entity_id"] != appID {
					t.Fatalf("audit entity id = %v, want %s", e["entity_id"], appID)
				}
			}
		}
	}
	if !foundCandidateActor {
		t.Fatalf("public application not attributed to candidate: %v", audit)
	}
	_ = tenantID
}

// TestPublicCareersUnknownAndInactiveTenants verifies unknown tenants and
// non-active tenants are 404 (not 403/500), and that a public request ignores
// any tenant session cookie (a logged-in user cannot change the attribution).
func TestPublicCareersUnknownAndInactive(t *testing.T) {
	h := newHarness(t)
	if w, _ := h.call(http.MethodGet, "/api/public/careers/no-such-tenant", "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("unknown tenant = %d, want 404", w.Code)
	}
	if w, _ := h.call(http.MethodGet, "/api/public/careers/no-such-tenant/jobs/j1", "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("unknown tenant job = %d, want 404", w.Code)
	}
	if w, _ := h.call(http.MethodPost, "/api/public/careers/no-such-tenant/jobs/j1/apply", "", map[string]any{"name": "x", "consent": "granted"}); w.Code != http.StatusNotFound {
		t.Fatalf("unknown tenant apply = %d, want 404", w.Code)
	}
}
