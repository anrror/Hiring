package application

import (
	"context"
	"errors"
	"testing"
	"time"

	memory "github.com/anrror/Hiring/go/internal/identity/adapters/memory"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

func setup() *Service {
	return NewService(memory.NewStore(), SimpleHasher{}, clock.Fixed{T: time.Unix(1000, 0)})
}

func TestBootstrapLoginAndAuthenticate(t *testing.T) {
	svc := setup()
	ctx := context.Background()
	if _, err := svc.BootstrapTenant(ctx, BootstrapRequest{TenantID: "tnt_a", Email: "admin@example.com", Name: "Admin", Password: "secret123"}); err != nil {
		t.Fatal(err)
	}
	res, err := svc.Login(ctx, "ADMIN@example.com", "secret123", "tnt_a")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if res.Token == "" || res.User.Role != "admin" {
		t.Fatalf("unexpected login result: %+v", res)
	}
	p, err := svc.AuthenticateAsTenant(ctx, res.Token, "tnt_a")
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if p.UserID != res.User.ID || p.TenantID != "tnt_a" {
		t.Fatalf("unexpected principal: %+v", p)
	}
}

func TestLoginRejectsWrongPasswordAndCrossTenant(t *testing.T) {
	svc := setup()
	ctx := context.Background()
	_, _ = svc.BootstrapTenant(ctx, BootstrapRequest{TenantID: "tnt_a", Email: "a@example.com", Name: "A", Password: "secret123"})
	if _, err := svc.Login(ctx, "a@example.com", "wrongpass", "tnt_a"); err == nil {
		t.Fatal("wrong password must fail")
	}
	if _, err := svc.Login(ctx, "a@example.com", "secret123", "tnt_b"); err == nil {
		t.Fatal("login to tenant without membership must fail")
	}
}

func TestCreateMemberAndRoleIsolation(t *testing.T) {
	svc := setup()
	ctx := context.Background()
	if _, err := svc.BootstrapTenant(ctx, BootstrapRequest{TenantID: "tnt_a", Email: "admin@example.com", Name: "Admin", Password: "secret123"}); err != nil {
		t.Fatal(err)
	}
	// Recruiter cannot add members.
	recCtx := tenant.With(context.Background(), tenant.ID("tnt_a"))
	recCtx = auth.With(recCtx, auth.Principal{UserID: "u1", TenantID: "tnt_a", Role: auth.RoleRecruiter})
	if _, err := svc.CreateMember(recCtx, CreateMemberRequest{Email: "r@example.com", Name: "R", Password: "secret123", Role: "recruiter"}); err == nil {
		t.Fatal("recruiter must not create members")
	}
	admCtx := tenant.With(context.Background(), tenant.ID("tnt_a"))
	admCtx = auth.With(admCtx, auth.Principal{UserID: "a1", TenantID: "tnt_a", Role: auth.RoleAdmin})
	v, err := svc.CreateMember(admCtx, CreateMemberRequest{Email: "r@example.com", Name: "R", Password: "secret123", Role: "recruiter"})
	if err != nil {
		t.Fatal(err)
	}
	if v.Role != "recruiter" || v.TenantID != "tnt_a" {
		t.Fatalf("unexpected view: %+v", v)
	}
}

func TestAPIKeyRejectsUnknownScopeAndMarksMachine(t *testing.T) {
	svc := setup()
	ctx := context.Background()
	_, _ = svc.BootstrapTenant(ctx, BootstrapRequest{TenantID: "tnt_a", Email: "scopes@example.com", Name: "Admin", Password: "secret123"})
	admCtx := tenant.With(ctx, tenant.ID("tnt_a"))
	admCtx = auth.With(admCtx, auth.Principal{UserID: "a1", TenantID: "tnt_a", Role: auth.RoleAdmin})
	if _, err := svc.CreateAPIKey(admCtx, "Bad", []string{"jobs:approve"}, time.Hour); err == nil {
		t.Fatal("unknown scope accepted")
	}
	key, err := svc.CreateAPIKey(admCtx, "CI", []string{"jobs:read"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.AuthenticateAPIKey(ctx, key.RawKey)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Machine || p.Role != auth.RoleRecruiter {
		t.Fatalf("machine principal flags: %+v", p)
	}
	if len(auth.MachineScopes()) == 0 || !auth.IsKnownScope("jobs:read") {
		t.Fatal("scope catalog missing jobs:read")
	}
}

func TestAPIKeyCreateAuthenticateRevoke(t *testing.T) {
	svc := setup()
	ctx := context.Background()
	_, _ = svc.BootstrapTenant(ctx, BootstrapRequest{TenantID: "tnt_a", Email: "admin@example.com", Name: "Admin", Password: "secret123"})
	admCtx := tenant.With(ctx, tenant.ID("tnt_a"))
	admCtx = auth.With(admCtx, auth.Principal{UserID: "a1", TenantID: "tnt_a", Role: auth.RoleAdmin})
	key, err := svc.CreateAPIKey(admCtx, "CI", []string{"jobs:read"}, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.AuthenticateAPIKey(ctx, key.RawKey)
	if err != nil {
		t.Fatal(err)
	}
	if p.TenantID != "tnt_a" || len(p.Scopes) != 1 {
		t.Fatalf("principal: %+v", p)
	}
	if err := svc.RevokeAPIKey(admCtx, key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AuthenticateAPIKey(ctx, key.RawKey); err == nil {
		t.Fatal("revoked key must fail authentication")
	}
}

func TestAPIKeyCrossTenantRevokeNotFound(t *testing.T) {
	svc := setup()
	ctx := context.Background()
	_, _ = svc.BootstrapTenant(ctx, BootstrapRequest{TenantID: "tnt_a", Email: "a@example.com", Name: "A", Password: "secret123"})
	admCtx := tenant.With(ctx, tenant.ID("tnt_a"))
	admCtx = auth.With(admCtx, auth.Principal{UserID: "a1", TenantID: "tnt_a", Role: auth.RoleAdmin})
	key, _ := svc.CreateAPIKey(admCtx, "CI", []string{"jobs:read"}, time.Hour)
	otherAdm := tenant.With(ctx, tenant.ID("tnt_b"))
	otherAdm = auth.With(otherAdm, auth.Principal{UserID: "b1", TenantID: "tnt_b", Role: auth.RoleAdmin})
	err := svc.RevokeAPIKey(otherAdm, key.ID)
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != "NOT_FOUND" {
		t.Fatalf("err = %v, want NOT_FOUND", err)
	}
}
