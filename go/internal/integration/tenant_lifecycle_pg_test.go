//go:build pgtest

package integration_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	identitypg "github.com/anrror/Hiring/go/internal/identity/adapters/postgres"
	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
	tenantpg "github.com/anrror/Hiring/go/internal/tenant/adapters/postgres"
	tenantapp "github.com/anrror/Hiring/go/internal/tenant/application"
)

// TestTenantLifecycleEnforcedOnPostgres verifies the full enforcement chain on
// real PostgreSQL: a platform admin suspends a tenant; the tenant's admin can
// no longer log in, its existing session stops authenticating, and its API key
// stops working. Reactivating restores access.
func TestTenantLifecycleEnforcedOnPostgres(t *testing.T) {
	ctx := context.Background()
	files, err := filepath.Glob("../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(ctx, pgHTTPMigDSN, files...); err != nil {
		t.Fatal(err)
	}
	appDB, err := postgres.Open(ctx, pgHTTPAppDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer appDB.Close()

	// Platform admin creates a fresh tenant so the test is isolated from other
	// data and repeatable.
	platformEmail := "lifecycle-ops@example.com"
	ident := identityapp.NewService(identitypg.NewStore(appDB), identityapp.DefaultScryptParams(), clock.System{}).
		WithTenantDirectory(tenantpg.NewRepo(appDB))
	if _, err := ident.BootstrapPlatformAdmin(ctx, platformEmail, "Lifecycle Ops", "secret123"); err != nil {
		t.Logf("bootstrap platform admin (may exist): %v", err)
	}
	login, err := ident.LoginPlatform(ctx, platformEmail, "secret123")
	if err != nil {
		t.Fatalf("platform login: %v", err)
	}
	p, err := ident.AuthenticatePlatform(ctx, login.Token)
	if err != nil {
		t.Fatal(err)
	}
	platCtx := auth.With(ctx, p)
	tenants := tenantapp.NewService(tenantpg.NewRepo(appDB), clock.System{})
	slug := "life-" + idgen.New("t")[2:12]
	tn, err := tenants.Create(platCtx, tenantapp.CreateRequest{Slug: slug, Name: "Lifecycle", Region: "cn-east"})
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	// Bootstrap the tenant admin. The email is unique per run so the user row
	// does not collide with earlier runs.
	tenantEmail := "life-admin-" + slug + "@example.com"
	if _, err := ident.BootstrapTenant(ctx, identityapp.BootstrapRequest{TenantID: tn.ID, Email: tenantEmail, Name: "Life Admin", Password: "secret123"}); err != nil {
		t.Fatalf("bootstrap tenant admin: %v", err)
	}
	tr, err := ident.Login(ctx, tenantEmail, "secret123", tn.ID)
	if err != nil {
		t.Fatalf("tenant login: %v", err)
	}
	if _, err := ident.AuthenticateAsTenant(ctx, tr.Token, tn.ID); err != nil {
		t.Fatalf("tenant authenticate before suspend: %v", err)
	}
	// Create an API key while the tenant is active.
	admCtx := tenant.With(ctx, tenant.ID(tn.ID))
	admCtx = auth.With(admCtx, auth.Principal{UserID: tr.User.ID, TenantID: tenant.ID(tn.ID), Role: auth.RoleAdmin})
	key, err := ident.CreateAPIKey(admCtx, "life key", []string{"jobs:read"}, 24*time.Hour)
	if err != nil {
		t.Fatalf("create api key: %v", err)
	}

	// Suspend the tenant.
	if _, err := tenants.Suspend(platCtx, tn.ID); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	if _, err := ident.Login(ctx, tenantEmail, "secret123", tn.ID); err == nil {
		t.Fatal("suspended tenant login accepted")
	}
	if _, err := ident.AuthenticateAsTenant(ctx, tr.Token, tn.ID); err == nil {
		t.Fatal("suspended tenant session still authenticates")
	}
	if _, err := ident.AuthenticateAPIKey(ctx, key.RawKey); err == nil {
		t.Fatal("suspended tenant api key still authenticates")
	}
	// Reactivate: access resumes.
	if _, err := tenants.Reactivate(platCtx, tn.ID); err != nil {
		t.Fatalf("reactivate: %v", err)
	}
	if _, err := ident.AuthenticateAsTenant(ctx, tr.Token, tn.ID); err != nil {
		t.Fatalf("session rejected after reactivation: %v", err)
	}
	// Clean up by closing the tenant at the end.
	t.Cleanup(func() { _, _ = tenants.Close(platCtx, tn.ID) })
}
