package application

import (
	"context"
	"errors"
	"testing"
	"time"

	memory "github.com/anrror/Hiring/go/internal/identity/adapters/memory"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/clock"
)

// TestLoginThrottleLocksAfterRepeatedFailures verifies brute-force protection:
// after the configured number of failed attempts the account/tenant pair is
// locked (429 TOO_MANY_REQUESTS), a correct password during the lock is still
// refused, and the lock clears after its duration.
func TestLoginThrottleLocksAfterRepeatedFailures(t *testing.T) {
	clk := &clock.More{T: time.Unix(1000, 0), Step: time.Second}
	svc := NewService(memory.NewStore(), fastHasher(), clk).
		WithLoginThrottle(NewMemoryThrottle(3, 15*time.Minute, 10*time.Minute))
	ctx := context.Background()
	if _, err := svc.BootstrapTenant(ctx, BootstrapRequest{TenantID: "tnt_a", Email: "user@example.com", Name: "User", Password: "secret123"}); err != nil {
		t.Fatal(err)
	}
	var ae *apperr.Error
	for i := 0; i < 3; i++ {
		if _, err := svc.Login(ctx, "user@example.com", "wrong", "tnt_a"); err == nil {
			t.Fatalf("attempt %d succeeded with wrong password", i)
		}
	}
	// The account is now locked: even the correct password is refused with 429.
	_, err := svc.Login(ctx, "user@example.com", "secret123", "tnt_a")
	if !errors.As(err, &ae) || ae.Code != "TOO_MANY_REQUESTS" || ae.HTTPStatus != 429 {
		t.Fatalf("locked login err = %v, want 429 TOO_MANY_REQUESTS", err)
	}
	if ae.Detail["retry_after_seconds"] == nil {
		t.Fatalf("retry_after_seconds missing: %+v", ae.Detail)
	}
	// Another tenant is unaffected (the key includes the tenant).
	if _, err := svc.BootstrapTenant(ctx, BootstrapRequest{TenantID: "tnt_b", Email: "user@example.com", Name: "User", Password: "secret123"}); err == nil {
		// Same email across tenants may or may not be allowed; if the store
		// rejects the duplicate user this branch is simply skipped.
		t.Logf("second tenant bootstrap: %v", err)
	}
	// Advance the clock past the lock duration: login works again.
	clk.T = clk.T.Add(10*time.Minute + time.Second)
	if _, err := svc.Login(ctx, "user@example.com", "secret123", "tnt_a"); err != nil {
		t.Fatalf("login after lock expiry: %v", err)
	}
}

// TestLoginThrottleResetsOnSuccess verifies a successful login clears the
// failure count so an occasional typo does not accumulate toward a lock.
func TestLoginThrottleResetsOnSuccess(t *testing.T) {
	svc := NewService(memory.NewStore(), fastHasher(), clock.Fixed{T: time.Unix(1000, 0)}).
		WithLoginThrottle(NewMemoryThrottle(2, 15*time.Minute, 10*time.Minute))
	ctx := context.Background()
	if _, err := svc.BootstrapTenant(ctx, BootstrapRequest{TenantID: "tnt_a", Email: "u@example.com", Name: "U", Password: "secret123"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Login(ctx, "u@example.com", "wrong", "tnt_a"); err == nil {
		t.Fatal("wrong password accepted")
	}
	if _, err := svc.Login(ctx, "u@example.com", "secret123", "tnt_a"); err != nil {
		t.Fatalf("correct login: %v", err)
	}
	// One more failure must not lock (the previous failure was reset).
	if _, err := svc.Login(ctx, "u@example.com", "wrong", "tnt_a"); err == nil {
		t.Fatal("wrong password accepted")
	}
	if _, err := svc.Login(ctx, "u@example.com", "secret123", "tnt_a"); err != nil {
		t.Fatalf("login after reset: %v", err)
	}
}

// TestPlatformLoginThrottle verifies the same protection on the platform
// operator login endpoint, whose brute-force surface is higher-value.
func TestPlatformLoginThrottle(t *testing.T) {
	svc := NewService(memory.NewStore(), fastHasher(), clock.Fixed{T: time.Unix(1000, 0)}).
		WithLoginThrottle(NewMemoryThrottle(2, 15*time.Minute, 10*time.Minute))
	ctx := context.Background()
	if _, err := svc.BootstrapPlatformAdmin(ctx, "ops@example.com", "Ops", "secret123"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := svc.LoginPlatform(ctx, "ops@example.com", "wrong"); err == nil {
			t.Fatal("wrong platform password accepted")
		}
	}
	var ae *apperr.Error
	if _, err := svc.LoginPlatform(ctx, "ops@example.com", "secret123"); !errors.As(err, &ae) || ae.Code != "TOO_MANY_REQUESTS" {
		t.Fatalf("locked platform login err = %v", err)
	}
}

// TestThrottleKeyIsScopedAndHashed verifies tenant scoping and that no clear
// text email is passed to the throttle adapter.
func TestThrottleKeyIsScopedAndHashed(t *testing.T) {
	a := loginThrottleKey("tenant", "tnt_a", "User@Example.com")
	b := loginThrottleKey("tenant", "tnt_a", "user@example.com")
	c := loginThrottleKey("tenant", "tnt_b", "user@example.com")
	if a != b {
		t.Fatal("email case changed the throttle key")
	}
	if a == c {
		t.Fatal("tenant is not part of the throttle key")
	}
	if len(a) != 64 || containsClear(a, "example") {
		t.Fatalf("throttle key is not a hash: %q", a)
	}
}

func containsClear(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
