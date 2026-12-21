// Command maintenance runs periodic housekeeping that must not be reachable
// from the HTTP API: it deletes session rows that are already expired or
// revoked and stale login-throttle rows, all across tenants.
//
// It connects with the janitor database role (migration 0018): that role has
// SELECT+DELETE only, RLS policies that expose only dead rows, and no access to
// tenant business tables. Passwords and DSNs are read from the environment and
// never logged.
package main

import (
	"context"
	"log"
	"os"
	"strconv"
	"time"

	identitypg "github.com/anrror/Hiring/go/internal/identity/adapters/postgres"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
)

func envDays(name string, def int) time.Duration {
	raw := os.Getenv(name)
	if raw == "" {
		return time.Duration(def) * 24 * time.Hour
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		log.Fatalf("%s must be a non-negative integer number of days", name)
	}
	return time.Duration(n) * 24 * time.Hour
}

func main() {
	dsn := os.Getenv("POSTGRES_MAINTENANCE_DSN")
	if dsn == "" {
		log.Fatal("POSTGRES_MAINTENANCE_DSN is required (janitor role connection)")
	}
	// Grace cutoffs. Defaults are deliberately conservative: a session must
	// have been dead for a month before it is removed, so a clock skew or a
	// late logout cannot delete something still in use.
	expiredGrace := envDays("MAINT_SESSIONS_EXPIRED_DAYS", 30)
	revokedGrace := envDays("MAINT_SESSIONS_REVOKED_DAYS", 30)
	throttleGrace := envDays("MAINT_LOGIN_THROTTLE_DAYS", 30)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	db, err := pgadapter.Open(ctx, dsn)
	if err != nil {
		log.Fatalf("open maintenance database: %v", err)
	}
	defer db.Close()

	now := time.Now().UTC()
	opts := identitypg.PurgeOptions{
		ExpiredBefore:  now.Add(-expiredGrace),
		RevokedBefore:  now.Add(-revokedGrace),
		ThrottleBefore: now.Add(-throttleGrace),
	}
	res, err := identitypg.NewJanitor(db).Purge(ctx, opts)
	if err != nil {
		log.Fatalf("purge: %v", err)
	}
	// Only counts and cutoffs are logged; no session or account identifiers.
	log.Printf("maintenance purge done: auth_sessions=%d platform_sessions=%d login_throttles=%d (expired_before=%s revoked_before=%s throttle_before=%s)",
		res.AuthSessions, res.PlatformSessions, res.Throttles,
		opts.ExpiredBefore.Format(time.RFC3339), opts.RevokedBefore.Format(time.RFC3339), opts.ThrottleBefore.Format(time.RFC3339))
}
