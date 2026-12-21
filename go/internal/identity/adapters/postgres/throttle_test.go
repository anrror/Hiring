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
	"github.com/anrror/Hiring/go/internal/platform/clock"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/jackc/pgx/v5"
)

const (
	throttleAppDSN = "postgres://ios_app:app_pw@127.0.0.1:55432/interviewos?sslmode=disable"
	throttleMigDSN = "postgres://ios_migrator:mig_pw@127.0.0.1:55432/interviewos?sslmode=disable"
)

func openThrottleTestDB(t *testing.T, ctx context.Context) *pgadapter.DB {
	t.Helper()
	files, err := filepath.Glob("../../../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := pgadapter.Migrate(ctx, throttleMigDSN, files...); err != nil {
		t.Fatal(err)
	}
	db, err := pgadapter.Open(ctx, throttleAppDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

func clearThrottleKey(t *testing.T, ctx context.Context, db *pgadapter.DB, key string) {
	t.Helper()
	if err := db.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		_, err := q.Exec(ctx, "DELETE FROM login_throttles WHERE key=$1", key)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// TestPostgresLoginThrottle verifies the shared throttle on real PostgreSQL:
// failures accumulate, the threshold locks, a second adapter instance sees the
// lock, the lock expires, and Reset clears it.
func TestPostgresLoginThrottle(t *testing.T) {
	ctx := context.Background()
	db := openThrottleTestDB(t, ctx)
	const key = "pg-throttle-test-key"
	clearThrottleKey(t, ctx, db, key)
	throttle := NewThrottle(db, 3, 15*time.Minute, 10*time.Minute)
	now := time.Now().UTC()
	for i := 0; i < 3; i++ {
		if err := throttle.RecordFailure(ctx, key, now); err != nil {
			t.Fatal(err)
		}
	}
	wait, err := throttle.Check(ctx, key, now)
	if err != nil {
		t.Fatal(err)
	}
	if wait <= 0 {
		t.Fatalf("wait = %v, want locked", wait)
	}
	// Another adapter instance (another replica) sees the same shared lock.
	second := NewThrottle(db, 3, 15*time.Minute, 10*time.Minute)
	if wait2, err := second.Check(ctx, key, now); err != nil || wait2 <= 0 {
		t.Fatalf("second replica wait=%v err=%v", wait2, err)
	}
	// After the lock expires the key is free.
	if wait3, err := second.Check(ctx, key, now.Add(11*time.Minute)); err != nil || wait3 != 0 {
		t.Fatalf("expired lock wait=%v err=%v", wait3, err)
	}
	// A failure after expiry starts a fresh window (not yet locked at 1 failure).
	if err := throttle.RecordFailure(ctx, key, now.Add(11*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if wait4, err := throttle.Check(ctx, key, now.Add(11*time.Minute)); err != nil || wait4 != 0 {
		t.Fatalf("after expiry one failure should not lock: wait=%v err=%v", wait4, err)
	}
	// Reset clears the entry.
	if err := throttle.Reset(ctx, key); err != nil {
		t.Fatal(err)
	}
	if wait5, err := throttle.Check(ctx, key, now); err != nil || wait5 != 0 {
		t.Fatalf("after reset wait=%v err=%v", wait5, err)
	}
}

// TestPostgresLoginThrottleThroughService verifies service-level lockout with
// the PostgreSQL adapter: after the configured failures the correct password is
// refused with 429 TOO_MANY_REQUESTS.
func TestPostgresLoginThrottleThroughService(t *testing.T) {
	ctx := context.Background()
	db := openThrottleTestDB(t, ctx)
	svc := identityapp.NewService(NewStore(db), identityapp.SimpleHasher{}, clock.System{}).
		WithLoginThrottle(NewThrottle(db, 2, 15*time.Minute, 10*time.Minute))
	email := "pg-throttle-user-" + t.Name() + "@example.com"
	if _, err := svc.BootstrapTenant(ctx, identityapp.BootstrapRequest{TenantID: "tnt_a", Email: email, Name: "T", Password: "secret123"}); err != nil {
		t.Logf("bootstrap (may exist): %v", err)
	}
	for i := 0; i < 2; i++ {
		_, _ = svc.Login(ctx, email, "wrong-password", "tnt_a")
	}
	var ae *apperr.Error
	_, err := svc.Login(ctx, email, "secret123", "tnt_a")
	if !errors.As(err, &ae) || ae.Code != "TOO_MANY_REQUESTS" {
		t.Fatalf("locked login err = %v, want TOO_MANY_REQUESTS", err)
	}
}

// Compile-time port checks.
var (
	_ identityapp.LoginThrottle = (*Throttle)(nil)
	_                           = identityapp.NewMemoryThrottle
)
