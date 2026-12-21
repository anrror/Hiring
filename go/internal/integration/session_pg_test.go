//go:build pgtest

package integration_test

import (
	"context"
	"testing"
	"time"

	identitypg "github.com/anrror/Hiring/go/internal/identity/adapters/postgres"
	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

// TestSessionRevocationWithPostgres verifies server-side logout on real
// PostgreSQL: the tenant and platform session rows are revoked through the
// narrow UPDATE policies (migration 0014), so a copied token stops working.
func TestSessionRevocationWithPostgres(t *testing.T) {
	ctx := context.Background()
	appDB := migratePlatformTests(t, ctx)
	ident := identityapp.NewService(identitypg.NewStore(appDB), identityapp.DefaultScryptParams(), clock.System{})

	// A tenant session: login, authenticate, logout, authenticate again.
	email := "logout-user@example.com"
	if _, err := ident.BootstrapTenant(ctx, identityapp.BootstrapRequest{TenantID: "tnt_a", Email: email, Name: "Logout User", Password: "secret123"}); err != nil {
		t.Logf("bootstrap tenant user (may already exist): %v", err)
	}
	res, err := ident.Login(ctx, email, "secret123", "tnt_a")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if _, err := ident.AuthenticateAsTenant(ctx, res.Token, "tnt_a"); err != nil {
		t.Fatalf("authenticate before logout: %v", err)
	}
	if err := ident.Logout(ctx, res.Token); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if _, err := ident.AuthenticateAsTenant(ctx, res.Token, "tnt_a"); err == nil {
		t.Fatal("tenant session still valid after server-side logout")
	}

	// A platform session: login, authenticate, logout, authenticate again.
	pemail := "logout-platform@example.com"
	if _, err := ident.BootstrapPlatformAdmin(ctx, pemail, "Logout Platform", "secret123"); err != nil {
		t.Logf("bootstrap platform admin (may already exist): %v", err)
	}
	pres, err := ident.LoginPlatform(ctx, pemail, "secret123")
	if err != nil {
		t.Fatalf("platform login: %v", err)
	}
	if _, err := ident.AuthenticatePlatform(ctx, pres.Token); err != nil {
		t.Fatalf("platform authenticate before logout: %v", err)
	}
	if err := ident.RevokePlatformSession(ctx, pres.Token); err != nil {
		t.Fatalf("platform revoke: %v", err)
	}
	if _, err := ident.AuthenticatePlatform(ctx, pres.Token); err == nil {
		t.Fatal("platform session still valid after logout")
	}

	// An API key principal is marked Machine and carries only its scopes.
	admCtx := tenant.With(ctx, tenant.ID("tnt_a"))
	admCtx = auth.With(admCtx, auth.Principal{UserID: "u-admin", TenantID: "tnt_a", Role: auth.RoleAdmin})
	key, err := ident.CreateAPIKey(admCtx, "pg scope key", []string{"jobs:read"}, time.Hour)
	if err != nil {
		t.Fatalf("create api key: %v", err)
	}
	kp, err := ident.AuthenticateAPIKey(ctx, key.RawKey)
	if err != nil {
		t.Fatalf("authenticate api key: %v", err)
	}
	if !kp.Machine || !kp.HasScope("jobs:read") || kp.HasScope("jobs:write") {
		t.Fatalf("machine principal: %+v", kp)
	}
}
