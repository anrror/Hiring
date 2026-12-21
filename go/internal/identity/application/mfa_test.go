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
)

// mfaUserCtx logs a freshly bootstrapped admin in and returns the session
// token plus the authenticated context for the MFA self-service use cases.
func mfaUserCtx(t *testing.T, svc *Service, tenantID, email string) (context.Context, string) {
	t.Helper()
	res, err := svc.Login(context.Background(), email, "secret123", tenantID)
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.AuthenticateAsTenant(context.Background(), res.Token, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	ctx := auth.With(context.Background(), p)
	return ctx, res.Token
}

func mfaTestService() *Service {
	return NewService(memory.NewStore(), SimpleHasher{}, clock.Fixed{T: time.Unix(1_700_000_000, 0)})
}

// TestMFAEnrollmentAndLogin verifies the full flow: begin returns a secret,
// confirm verifies a code and enables MFA, login without/with a wrong code is
// refused with MFA_REQUIRED/MFA_INVALID, and a correct code logs in.
func TestMFAEnrollmentAndLogin(t *testing.T) {
	svc := mfaTestService()
	if _, err := svc.BootstrapTenant(context.Background(), BootstrapRequest{
		TenantID: "tnt_a", Email: "mfa@example.com", Name: "MFA User", Password: "secret123",
	}); err != nil {
		t.Fatal(err)
	}
	ctx, _ := mfaUserCtx(t, svc, "tnt_a", "mfa@example.com")
	// Before enrollment MFA is off and the password alone logs in.
	if st, err := svc.MFAStatus(ctx); err != nil || st.Enabled {
		t.Fatalf("initial status = %+v, %v", st, err)
	}
	begin, err := svc.BeginMFAEnrollment(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if len(begin.Secret) != 32 || begin.OtpauthURL == "" {
		t.Fatalf("begin = %+v", begin)
	}
	// Confirm with a wrong code is 400 and does not enable.
	var ae *apperr.Error
	if _, err := svc.ConfirmMFAEnrollment(ctx, "000000"); !errors.As(err, &ae) || ae.Code != "VALIDATION" {
		t.Fatalf("wrong confirm code = %v, want VALIDATION", err)
	}
	if st, _ := svc.MFAStatus(ctx); st.Enabled {
		t.Fatal("MFA enabled after wrong code")
	}
	// Confirm with the current code enables MFA.
	code, err := totpCode(begin.Secret, time.Unix(1_700_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	st, err := svc.ConfirmMFAEnrollment(ctx, code)
	if err != nil || !st.Enabled {
		t.Fatalf("confirm = %+v, %v", st, err)
	}
	// Password-only login is refused with the dedicated code, no token.
	if res, err := svc.Login(context.Background(), "mfa@example.com", "secret123", "tnt_a"); err == nil || res != nil {
		t.Fatal("login without MFA code succeeded")
	} else if ae, _ := apperr.As(err); ae == nil || ae.Code != "MFA_REQUIRED" || ae.HTTPStatus != 401 {
		t.Fatalf("missing code err = %v, want 401 MFA_REQUIRED", err)
	}
	// A wrong code is refused and counts toward the throttle.
	if _, err := svc.LoginWithCode(context.Background(), "mfa@example.com", "secret123", "tnt_a", "000000"); err == nil {
		t.Fatal("login with wrong MFA code succeeded")
	} else if ae, _ := apperr.As(err); ae == nil || ae.Code != "MFA_INVALID" {
		t.Fatalf("wrong code err = %v, want MFA_INVALID", err)
	}
	// Correct code logs in and issues a session.
	res, err := svc.LoginWithCode(context.Background(), "mfa@example.com", "secret123", "tnt_a", code)
	if err != nil || res.Token == "" {
		t.Fatalf("login with code: %v", err)
	}
	// Disable MFA; password-only login works again.
	p, err := svc.Authenticate(context.Background(), res.Token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DisableMFA(auth.With(context.Background(), p)); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if _, err := svc.Login(context.Background(), "mfa@example.com", "secret123", "tnt_a"); err != nil {
		t.Fatalf("login after disable: %v", err)
	}
}

// TestMFAConfirmRequiresEnrollment verifies confirm without a started
// enrollment fails with 400, and disable without enabled MFA conflicts.
func TestMFAConfirmRequiresEnrollment(t *testing.T) {
	svc := mfaTestService()
	if _, err := svc.BootstrapTenant(context.Background(), BootstrapRequest{
		TenantID: "tnt_a", Email: "nomfa@example.com", Name: "No MFA", Password: "secret123",
	}); err != nil {
		t.Fatal(err)
	}
	ctx, _ := mfaUserCtx(t, svc, "tnt_a", "nomfa@example.com")
	var ae *apperr.Error
	if _, err := svc.ConfirmMFAEnrollment(ctx, "123456"); !errors.As(err, &ae) || ae.Code != "VALIDATION" {
		t.Fatalf("confirm without begin err = %v", err)
	}
	if _, err := svc.DisableMFA(ctx); !errors.As(err, &ae) || ae.Code != "CONFLICT" {
		t.Fatalf("disable without enabled err = %v", err)
	}
}

// TestMFANotAvailableToMachinesOrPlatform verifies API keys and platform admin
// contexts cannot manage tenant-user MFA, and unauthenticated calls fail closed.
func TestMFANotAvailableToMachines(t *testing.T) {
	svc := mfaTestService()
	ctx := auth.With(context.Background(), auth.Principal{UserID: "apikey:key1", TenantID: "tnt_a", Role: auth.RoleRecruiter, Machine: true})
	if _, err := svc.MFAStatus(ctx); err == nil {
		t.Fatal("machine read MFA status")
	}
	if _, err := svc.BeginMFAEnrollment(ctx); err == nil {
		t.Fatal("machine began MFA enrollment")
	}
	if _, err := svc.MFAStatus(context.Background()); err == nil {
		t.Fatal("unauthenticated read MFA status")
	}
	plat := auth.With(context.Background(), auth.Principal{UserID: "ops", PlatformAdmin: true, Role: auth.RoleAdmin})
	if _, err := svc.BeginMFAEnrollment(plat); err == nil {
		t.Fatal("platform admin began tenant MFA enrollment")
	}
}
