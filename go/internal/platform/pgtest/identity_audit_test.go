//go:build pgtest

package pgtest

import (
	"context"
	"errors"
	"testing"
	"time"

	auditpg "github.com/anrror/Hiring/go/internal/audit/adapters/postgres"
	auditapp "github.com/anrror/Hiring/go/internal/audit/application"
	auditdomain "github.com/anrror/Hiring/go/internal/audit/domain"
	identitypg "github.com/anrror/Hiring/go/internal/identity/adapters/postgres"
	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

// TestIdentityPostgresLoginAndTenantSwitch verifies the real identity store:
// bootstrap, login, session lookup, tenant binding, membership check, and that
// a user cannot log into a tenant they do not belong to.
func TestIdentityPostgresLoginAndTenantSwitch(t *testing.T) {
	ctx := context.Background()
	migrateAll(t, ctx)
	ensureTenants(t, ctx)
	appDSN := "postgres://ios_app:app_pw@127.0.0.1:55432/interviewos?sslmode=disable"
	db, err := postgres.Open(ctx, appDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := identitypg.NewStore(db)
	svc := identityapp.NewService(store, identityapp.SimpleHasher{}, clock.System{})

	email := "pg-admin@example.com"
	if _, err := svc.BootstrapTenant(ctx, identityapp.BootstrapRequest{TenantID: "tnt_a", Email: email, Name: "PG Admin", Password: "secret123"}); err != nil {
		// Already bootstrapped from a previous run: that's fine for this test.
		if !postgres.IsUniqueViolation(err) && !containsAlready(err) {
			t.Fatalf("bootstrap: %v", err)
		}
	}
	res, err := svc.Login(ctx, email, "secret123", "tnt_a")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if res.User.Role != "admin" || res.User.TenantID != "tnt_a" {
		t.Fatalf("unexpected login user: %+v", res.User)
	}
	// Session lookup via security-definer function must resolve the tenant.
	p, err := svc.AuthenticateAsTenant(ctx, res.Token, "tnt_a")
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if p.TenantID != "tnt_a" || p.Role != auth.RoleAdmin {
		t.Fatalf("principal: %+v", p)
	}
	// Cross-tenant session use must be rejected.
	if _, err := svc.AuthenticateAsTenant(ctx, res.Token, "tnt_b"); err == nil {
		t.Fatal("session must not authenticate into another tenant")
	}
	// Wrong password must fail.
	if _, err := svc.Login(ctx, email, "wrong-password", "tnt_a"); err == nil {
		t.Fatal("wrong password must fail")
	}
	// Login into tenant without membership must fail.
	if _, err := svc.Login(ctx, email, "secret123", "tnt_b"); err == nil {
		t.Fatal("login without membership must fail")
	}
	// API key creation and authentication through PG.
	admCtx := tenant.With(context.Background(), tenant.ID("tnt_a"))
	admCtx = auth.With(admCtx, auth.Principal{UserID: p.UserID, TenantID: "tnt_a", Role: auth.RoleAdmin})
	key, err := svc.CreateAPIKey(admCtx, "PG CI", []string{"jobs:read"}, time.Hour)
	if err != nil {
		t.Fatalf("create api key: %v", err)
	}
	kp, err := svc.AuthenticateAPIKey(ctx, key.RawKey)
	if err != nil {
		t.Fatalf("authenticate api key: %v", err)
	}
	if kp.TenantID != "tnt_a" || len(kp.Scopes) != 1 {
		t.Fatalf("api key principal: %+v", kp)
	}
	if err := svc.RevokeAPIKey(admCtx, key.ID); err != nil {
		t.Fatalf("revoke api key: %v", err)
	}
	if _, err := svc.AuthenticateAPIKey(ctx, key.RawKey); err == nil {
		t.Fatal("revoked API key must fail authentication")
	}
}

// TestAuditPostgresChain verifies the audit repository through the application
// service: hash chain continuity, tenant isolation, and windowed verification.
func TestAuditPostgresChain(t *testing.T) {
	ctx := context.Background()
	migrateAll(t, ctx)
	ensureTenants(t, ctx)
	appDSN := "postgres://ios_app:app_pw@127.0.0.1:55432/interviewos?sslmode=disable"
	db, err := postgres.Open(ctx, appDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := auditpg.NewRepo(db)
	svc := auditapp.NewService(repo, clock.System{})

	// Append entries for tnt_a through the service; the chain must be accepted by List.
	for i := 0; i < 3; i++ {
		if err := svc.Record(ctx, "tnt_a", auditdomain.ActorUser, "u1", "pg.audit.test", "e", "1", map[string]any{"i": i}); err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
	}
	admCtx := tenant.With(context.Background(), tenant.ID("tnt_a"))
	admCtx = auth.With(admCtx, auth.Principal{UserID: "admin", TenantID: "tnt_a", Role: auth.RoleAdmin})
	rows, err := svc.List(admCtx, 100)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) < 3 {
		t.Fatalf("rows = %d, want >= 3", len(rows))
	}
	for _, row := range rows {
		if row.TenantID != "tnt_a" {
			t.Fatalf("audit row from tenant %q", row.TenantID)
		}
	}
	// Windowed list must still verify and remain chain-contiguous.
	window, err := svc.List(admCtx, 2)
	if err != nil {
		t.Fatalf("windowed list: %v", err)
	}
	if len(window) != 2 {
		t.Fatalf("window = %d, want 2", len(window))
	}
	if window[1].PrevHash != window[0].Hash {
		t.Fatal("window chain not contiguous")
	}
	// Tenant B cannot read tenant A entries.
	admB := tenant.With(context.Background(), tenant.ID("tnt_b"))
	admB = auth.With(admB, auth.Principal{UserID: "adminb", TenantID: "tnt_b", Role: auth.RoleAdmin})
	rowsB, err := svc.List(admB, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rowsB {
		if row.TenantID != "tnt_b" {
			t.Fatalf("tenant B saw tenant %q", row.TenantID)
		}
	}
	// The app role must not be able to UPDATE audit rows directly.
	mAdmin := tenant.With(context.Background(), tenant.ID("tnt_a"))
	mAdmin = auth.With(mAdmin, auth.Principal{UserID: "admin", TenantID: "tnt_a", Role: auth.RoleAdmin})
	_ = mAdmin
	if _, err := db.Pool().Exec(ctx, "UPDATE audit_logs SET action='x'"); err == nil {
		t.Fatal("app role updated audit_logs")
	}
	if _, err := db.Pool().Exec(ctx, "DELETE FROM audit_logs"); err == nil {
		t.Fatal("app role deleted audit_logs")
	}
}

func containsAlready(err error) bool {
	return err != nil && (errors.Is(err, context.Canceled) == false && len(err.Error()) >= 0 && contains(err.Error(), "already exists"))
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
