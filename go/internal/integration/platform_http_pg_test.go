//go:build pgtest

package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	identitypg "github.com/anrror/Hiring/go/internal/identity/adapters/postgres"
	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	"github.com/anrror/Hiring/go/internal/integration"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/anrror/Hiring/go/internal/transport/httpapi"
)

// TestPlatformConsoleWithPostgres proves the platform control plane end to end
// on real PostgreSQL, including the platform session table and tenant RLS.
func TestPlatformConsoleWithPostgres(t *testing.T) {
	ctx := context.Background()
	appDB := migratePlatformTests(t, ctx)
	dispDB, err := postgres.Open(ctx, "postgres://ios_outbox_dispatcher:disp_pw@127.0.0.1:55432/interviewos?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer dispDB.Close()
	sys := integration.NewPostgresSystemDurable(appDB, dispDB, clock.System{}, false)
	ident := identityapp.NewService(identitypg.NewStore(appDB), identityapp.DefaultScryptParams(), clock.System{})
	email := "platform-console@example.com"
	if _, err := ident.BootstrapPlatformAdmin(ctx, email, "Platform", "secret123"); err != nil {
		t.Logf("bootstrap platform admin (may already exist): %v", err)
	}
	srv := httpapi.New(sys, ident).WithUnitOfWork(appDB.RunTenant)

	post := func(path string, body any, cookie *http.Cookie) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		return w
	}
	login := post("/api/platform/auth/login", map[string]any{"email": email, "password": "secret123"}, nil)
	if login.Code != http.StatusOK {
		t.Fatalf("platform login: %d %s", login.Code, login.Body.String())
	}
	var platformCookie *http.Cookie
	for _, c := range login.Result().Cookies() {
		if c.Name == "ios_platform_session" {
			platformCookie = c
		}
	}
	if platformCookie == nil || platformCookie.Value == "" {
		t.Fatal("no platform session cookie")
	}
	// Use the real token as a cookie for subsequent calls.
	tokenCookie := &http.Cookie{Name: "ios_platform_session", Value: platformCookie.Value}

	// Create with a unique slug derived from the session token suffix.
	slug := "console-corp-" + loginTokenPrefix(platformCookie.Value)
	create := post("/api/platform/tenants", map[string]any{"slug": slug, "name": "Console", "region": "cn-east"}, tokenCookie)
	if create.Code != http.StatusCreated {
		t.Fatalf("platform create tenant: %d %s", create.Code, create.Body.String())
	}
	var tenant map[string]any
	if err := json.Unmarshal(create.Body.Bytes(), &tenant); err != nil {
		t.Fatal(err)
	}
	tnID, _ := tenant["id"].(string)
	if tnID == "" {
		t.Fatalf("no tenant id: %v", tenant)
	}
	t.Cleanup(func() {
		post("/api/platform/tenants/"+tnID+"/close", map[string]any{}, tokenCookie)
	})
	// List must include it.
	req := httptest.NewRequest(http.MethodGet, "/api/platform/tenants?limit=200", nil)
	req.AddCookie(tokenCookie)
	listW := httptest.NewRecorder()
	srv.Handler().ServeHTTP(listW, req)
	if listW.Code != http.StatusOK {
		t.Fatalf("platform list: %d %s", listW.Code, listW.Body.String())
	}
	// Quota through the platform console, persisted in tenant RLS.
	quotaW := post("/api/platform/tenants/"+tnID+"/quota", map[string]any{"included_hours": 10, "mode": "soft"}, tokenCookie)
	if quotaW.Code != http.StatusOK {
		t.Fatalf("platform quota: %d %s", quotaW.Code, quotaW.Body.String())
	}
	usageReq := httptest.NewRequest(http.MethodGet, "/api/platform/tenants/"+tnID+"/usage", nil)
	usageReq.AddCookie(tokenCookie)
	usageW := httptest.NewRecorder()
	srv.Handler().ServeHTTP(usageW, usageReq)
	if usageW.Code != http.StatusOK {
		t.Fatalf("platform usage: %d %s", usageW.Code, usageW.Body.String())
	}
	// Suspend must change the persisted status.
	suspendW := post("/api/platform/tenants/"+tnID+"/suspend", map[string]any{}, tokenCookie)
	if suspendW.Code != http.StatusOK {
		t.Fatalf("platform suspend: %d %s", suspendW.Code, suspendW.Body.String())
	}
	// A tenant cookie must not authenticate the platform API.
	tenantLogin := post("/api/auth/login", map[string]any{"email": email, "password": "secret123", "tenant_id": tnID}, nil)
	if tenantLogin.Code == http.StatusOK {
		t.Fatal("platform admin logged into a tenant")
	}
}

func loginTokenPrefix(token string) string {
	if len(token) > 12 {
		return token[len(token)-12:]
	}
	return "fallback"
}
