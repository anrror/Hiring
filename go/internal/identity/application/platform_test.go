package application

import (
	"context"
	"testing"
	"time"

	memory "github.com/anrror/Hiring/go/internal/identity/adapters/memory"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

// stubDirectory drives the tenant lifecycle check without a database.
type stubDirectory struct{ status map[string]string }

func (d stubDirectory) TenantStatus(_ context.Context, tenantID string) (string, error) {
	return d.status[tenantID], nil
}

func TestSuspendedTenantCannotLoginOrAuthenticate(t *testing.T) {
	dir := stubDirectory{status: map[string]string{"tnt_a": "active"}}
	svc := NewService(memory.NewStore(), fastHasher(), clock.Fixed{T: time.Unix(1000, 0)}).WithTenantDirectory(dir)
	ctx := context.Background()
	if _, err := svc.BootstrapTenant(ctx, BootstrapRequest{TenantID: "tnt_a", Email: "tenant@example.com", Name: "A", Password: "secret123"}); err != nil {
		t.Fatal(err)
	}
	res, err := svc.Login(ctx, "tenant@example.com", "secret123", "tnt_a")
	if err != nil {
		t.Fatalf("active tenant login: %v", err)
	}
	// Suspend: new logins and existing sessions are refused.
	dir.status["tnt_a"] = "suspended"
	if _, err := svc.Login(ctx, "tenant@example.com", "secret123", "tnt_a"); err == nil {
		t.Fatal("suspended tenant login accepted")
	}
	if _, err := svc.AuthenticateAsTenant(ctx, res.Token, "tnt_a"); err == nil {
		t.Fatal("suspended tenant session still authenticates")
	}
	// API keys are refused too.
	admCtx := tenant.With(ctx, tenant.ID("tnt_a"))
	admCtx = auth.With(admCtx, auth.Principal{UserID: "a1", TenantID: "tnt_a", Role: auth.RoleAdmin})
	key, err := svc.CreateAPIKey(admCtx, "CI", []string{"jobs:read"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AuthenticateAPIKey(ctx, key.RawKey); err == nil {
		t.Fatal("suspended tenant API key still authenticates")
	}
	// Reactivate: access resumes.
	dir.status["tnt_a"] = "active"
	if _, err := svc.AuthenticateAsTenant(ctx, res.Token, "tnt_a"); err != nil {
		t.Fatalf("reactivated tenant session rejected: %v", err)
	}
}

func TestClosedTenantCannotLogin(t *testing.T) {
	dir := stubDirectory{status: map[string]string{"tnt_c": "closed"}}
	svc := NewService(memory.NewStore(), fastHasher(), clock.Fixed{T: time.Unix(1000, 0)}).WithTenantDirectory(dir)
	ctx := context.Background()
	if _, err := svc.BootstrapTenant(ctx, BootstrapRequest{TenantID: "tnt_c", Email: "closed@example.com", Name: "C", Password: "secret123"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Login(ctx, "closed@example.com", "secret123", "tnt_c"); err == nil {
		t.Fatal("closed tenant login accepted")
	}
}

func TestPlatformAdminBootstrapLoginAndAuthenticate(t *testing.T) {
	svc := NewService(memory.NewStore(), fastHasher(), clock.Fixed{T: time.Unix(1000, 0)})
	ctx := context.Background()
	u, err := svc.BootstrapPlatformAdmin(ctx, "ops@example.com", "Ops", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	if !u.PlatformAdmin || u.Role != "" || u.TenantID != "" {
		t.Fatalf("unexpected admin view: %+v", u)
	}
	res, err := svc.LoginPlatform(ctx, "ops@example.com", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.AuthenticatePlatform(ctx, res.Token)
	if err != nil {
		t.Fatalf("authenticate platform: %v", err)
	}
	if !p.PlatformAdmin || p.UserID != u.ID || p.TenantID != "" {
		t.Fatalf("unexpected principal: %+v", p)
	}
	// Wrong password and unknown account fail the same way.
	if _, err := svc.LoginPlatform(ctx, "ops@example.com", "wrongpass"); err == nil {
		t.Fatal("wrong password accepted")
	}
	if _, err := svc.LoginPlatform(ctx, "nobody@example.com", "secret123"); err == nil {
		t.Fatal("unknown account accepted")
	}
	// A tenant admin is not a platform admin.
	if _, err := svc.BootstrapTenant(ctx, BootstrapRequest{TenantID: "tnt_a", Email: "tenant-admin@example.com", Name: "A", Password: "secret123"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.LoginPlatform(ctx, "tenant-admin@example.com", "secret123"); err == nil {
		t.Fatal("tenant admin must not log into the platform console")
	}
}

func TestPlatformAdminSessionRejectedByTenantUseCases(t *testing.T) {
	svc := NewService(memory.NewStore(), fastHasher(), clock.Fixed{T: time.Unix(1000, 0)})
	ctx := context.Background()
	if _, err := svc.BootstrapPlatformAdmin(ctx, "ops@example.com", "Ops", "secret123"); err != nil {
		t.Fatal(err)
	}
	res, err := svc.LoginPlatform(ctx, "ops@example.com", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.AuthenticatePlatform(ctx, res.Token)
	if err != nil {
		t.Fatal(err)
	}
	// A platform session must not be accepted as a tenant login token.
	tenantCtx := tenant.With(ctx, tenant.ID("tnt_a"))
	if _, err := svc.Authenticate(ctx, res.Token); err == nil {
		t.Fatal("platform session accepted as tenant session")
	}
	if _, err := svc.AuthenticateAsTenant(ctx, res.Token, "tnt_a"); err == nil {
		t.Fatal("platform session accepted as tenant session")
	}
	// Even with a tenant context attached, tenant guards must reject the principal.
	guarded := auth.With(tenantCtx, p)
	if _, _, err := auth.Guard(guarded); err == nil {
		t.Fatal("platform admin principal passed tenant Guard")
	}
	if _, err := auth.PlatformGuard(guarded); err != nil {
		t.Fatalf("platform guard rejected platform admin: %v", err)
	}
}

func TestTenantAdminSessionRejectedByPlatformLogin(t *testing.T) {
	svc := NewService(memory.NewStore(), fastHasher(), clock.Fixed{T: time.Unix(1000, 0)})
	ctx := context.Background()
	if _, err := svc.BootstrapPlatformAdmin(ctx, "ops@example.com", "Ops", "secret123"); err != nil {
		t.Fatal(err)
	}
	res, err := svc.LoginPlatform(ctx, "ops@example.com", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	// Platform session cannot be used with the tenant AuthenticateAsTenant path.
	if _, err := svc.AuthenticateAsTenant(ctx, res.Token, ""); err == nil {
		t.Fatal("platform session accepted by tenant authentication")
	}
}
