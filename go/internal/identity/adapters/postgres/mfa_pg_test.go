//go:build pgtest

package postgres

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
)

// TestMFAPersistsOnPostgres verifies that a pending and then enabled MFA secret
// survives a PostgreSQL round trip and that login against the persisted user
// enforces the code (MFA_REQUIRED without it, success with it).
func TestMFAPersistsOnPostgres(t *testing.T) {
	ctx := context.Background()
	files, err := filepath.Glob("../../../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := pgadapter.Migrate(ctx, throttleMigDSN, files...); err != nil {
		t.Fatal(err)
	}
	app, err := pgadapter.Open(ctx, throttleAppDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	svc := identityapp.NewService(NewStore(app), identityapp.SimpleHasher{}, clock.System{})
	// Unique email per run inside the seeded tnt_a tenant: a membership requires
	// an existing tenants row (foreign key and RLS), and a fresh user avoids a
	// bootstrap conflict from an earlier run.
	suffix := time.Now().Format("150405.000000")
	email := "mfa-pg-" + suffix + "@example.com"
	tenantID := "tnt_a"
	_, _ = svc.BootstrapTenant(ctx, identityapp.BootstrapRequest{TenantID: tenantID, Email: email, Name: "MFA PG", Password: "secret123"})
	// If the tenant already existed from a prior run, login still works.
	res, err := svc.Login(ctx, email, "secret123", tenantID)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	p, err := svc.AuthenticateAsTenant(ctx, res.Token, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	userCtx := auth.With(ctx, p)
	begin, err := svc.BeginMFAEnrollment(userCtx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	// Pending secret is persisted but MFA is not yet enabled: a password-only
	// login still succeeds at this point.
	if _, err := svc.Login(ctx, email, "secret123", tenantID); err != nil {
		t.Fatalf("login while pending: %v", err)
	}
	code, err := identityapp.TOTPForTest(begin.Secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if st, err := svc.ConfirmMFAEnrollment(userCtx, code); err != nil || !st.Enabled {
		t.Fatalf("confirm: %+v %v", st, err)
	}
	// A new service instance (fresh read from PostgreSQL) must enforce MFA.
	fresh := identityapp.NewService(NewStore(app), identityapp.SimpleHasher{}, clock.System{})
	if _, err := fresh.Login(ctx, email, "secret123", tenantID); err == nil {
		t.Fatal("password-only login after MFA persisted succeeded")
	} else if ae, _ := apperr.As(err); ae == nil || ae.Code != "MFA_REQUIRED" {
		t.Fatalf("missing code err = %v, want MFA_REQUIRED", err)
	}
	if _, err := fresh.LoginWithCode(ctx, email, "secret123", tenantID, code); err != nil {
		t.Fatalf("login with persisted code: %v", err)
	}
	var _ = errors.Is
}
