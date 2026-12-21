//go:build pgtest

package postgres

import (
	"context"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/jackc/pgx/v5"
)

const janitorDSN = "postgres://ios_janitor:jan_pw@127.0.0.1:55432/interviewos?sslmode=disable"

func janitorDB(t *testing.T, ctx context.Context) *pgadapter.DB {
	t.Helper()
	files, err := filepath.Glob("../../../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := pgadapter.Migrate(ctx, throttleMigDSN, files...); err != nil {
		t.Fatal(err)
	}
	db, err := pgadapter.Open(ctx, janitorDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

// TestJanitorDeletesOnlyDeadSessions verifies the maintenance role's narrow
// access: it can delete expired or revoked sessions across tenants, cannot see
// or delete a live session, and its grace cutoff is respected.
func TestJanitorDeletesOnlyDeadSessions(t *testing.T) {
	ctx := context.Background()
	db := janitorDB(t, ctx)
	now := time.Now().UTC()
	// Seed via the migrator (owner) so RLS does not restrict fixture setup.
	owner, err := pgadapter.Open(ctx, throttleMigDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	const tenant = "tnt_janitor_test"
	// A user row is required by the auth_sessions foreign key.
	if _, err := owner.Pool().Exec(ctx, `INSERT INTO users (id, email, name, password_hash) VALUES ('u_janitor', 'janitor@example.com', 'Janitor', 'x') ON CONFLICT (id) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if err := owner.WithTenant(ctx, tenant, func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ($1,$1,$1,'active','pooled','cn-east') ON CONFLICT (id) DO NOTHING`, tenant)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// live: valid for another day. dead: expired 90 days ago (past the 30-day
	// grace cutoff). revoked: revoked 60 days ago, expiry still in the future.
	live := now.Add(24 * time.Hour)
	expired := now.Add(-90 * 24 * time.Hour)
	revokedAt := now.Add(-60 * 24 * time.Hour)
	// Idempotent fixture: drop any previous test rows for this tenant.
	if err := owner.WithTenant(ctx, tenant, func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `DELETE FROM auth_sessions WHERE id IN ('ses_jan_live','ses_jan_dead','ses_jan_revoked')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	insert := func(id, hash string, expires time.Time, revoked *time.Time) {
		t.Helper()
		if err := owner.WithTenant(ctx, tenant, func(ctx context.Context, q pgadapter.Querier) error {
			_, err := q.Exec(ctx, `INSERT INTO auth_sessions (id, tenant_id, user_id, token_hash, expires_at, revoked_at, created_at)
				VALUES ($1,$2,'u_janitor',$3,$4,$5,now())`, id, tenant, hash, expires, revoked)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	insert("ses_jan_live", "hash_jan_live", live, nil)
	insert("ses_jan_dead", "hash_jan_dead", expired, nil)
	insert("ses_jan_revoked", "hash_jan_revoked", live, &revokedAt)

	// The janitor may SELECT only dead rows: the live row is invisible even to
	// its own connection, so a leaked maintenance credential cannot read a
	// valid session.
	if err := db.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		var liveRows, deadRows int
		if err := q.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE id='ses_jan_live'),
			count(*) FILTER (WHERE id IN ('ses_jan_dead','ses_jan_revoked'))
			FROM auth_sessions WHERE id IN ('ses_jan_live','ses_jan_dead','ses_jan_revoked')`).Scan(&liveRows, &deadRows); err != nil {
			return err
		}
		if liveRows != 0 {
			t.Fatalf("janitor can see %d live session row(s)", liveRows)
		}
		if deadRows != 2 {
			t.Fatalf("janitor sees %d dead session rows, want 2", deadRows)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	jan := NewJanitor(db)
	res, err := jan.Purge(ctx, PurgeOptions{
		ExpiredBefore:  now.Add(-30 * 24 * time.Hour),
		RevokedBefore:  now.Add(-30 * 24 * time.Hour),
		ThrottleBefore: now.Add(-30 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("purge: %v", err)
	}
	if res.AuthSessions < 2 {
		t.Fatalf("purged auth sessions = %d, want the expired and the revoked row", res.AuthSessions)
	}
	count := func(id string) int {
		t.Helper()
		var n int
		// FORCE RLS applies to the owner too: the check must set the tenant
		// context, otherwise every row is invisible (false pass).
		if err := owner.WithTenant(ctx, tenant, func(ctx context.Context, q pgadapter.Querier) error {
			return q.QueryRow(ctx, `SELECT count(*) FROM auth_sessions WHERE id=$1`, id).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count("ses_jan_live") != 1 {
		t.Fatal("live session deleted by janitor")
	}
	if count("ses_jan_dead") != 0 {
		t.Fatal("expired session survived janitor")
	}
	if count("ses_jan_revoked") != 0 {
		t.Fatal("revoked session survived janitor")
	}
}

// TestJanitorRespectsGraceCutoff verifies that a session expired yesterday but
// within the grace window (cutoff 30 days) is NOT deleted.
func TestJanitorRespectsGraceCutoff(t *testing.T) {
	ctx := context.Background()
	db := janitorDB(t, ctx)
	now := time.Now().UTC()
	owner, err := pgadapter.Open(ctx, throttleMigDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	const tenant = "tnt_janitor_test"
	// A user row is required by the auth_sessions foreign key.
	if _, err := owner.Pool().Exec(ctx, `INSERT INTO users (id, email, name, password_hash) VALUES ('u_janitor', 'janitor@example.com', 'Janitor', 'x') ON CONFLICT (id) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if err := owner.WithTenant(ctx, tenant, func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ($1,$1,$1,'active','pooled','cn-east') ON CONFLICT (id) DO NOTHING`, tenant)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	recent := now.Add(-24 * time.Hour)
	if err := owner.WithTenant(ctx, tenant, func(ctx context.Context, q pgadapter.Querier) error {
		if _, err := q.Exec(ctx, `DELETE FROM auth_sessions WHERE id='ses_jan_recent'`); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `INSERT INTO auth_sessions (id, tenant_id, user_id, token_hash, expires_at, created_at)
			VALUES ('ses_jan_recent', $1, 'u_janitor', 'hash_jan_recent', $2, now())`, tenant, recent)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	jan := NewJanitor(db)
	if _, err := jan.Purge(ctx, PurgeOptions{
		ExpiredBefore:  now.Add(-30 * 24 * time.Hour),
		RevokedBefore:  now.Add(-30 * 24 * time.Hour),
		ThrottleBefore: now.Add(-30 * 24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := owner.WithTenant(ctx, tenant, func(ctx context.Context, q pgadapter.Querier) error {
		return q.QueryRow(ctx, `SELECT count(*) FROM auth_sessions WHERE id='ses_jan_recent'`).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatal("session inside the grace window was deleted")
	}
}

// TestJanitorPurgeOptionsValidation verifies required grace cutoffs and that a
// future cutoff is rejected before any row is deleted.
func TestJanitorPurgeOptionsValidation(t *testing.T) {
	ctx := context.Background()
	db := janitorDB(t, ctx)
	jan := NewJanitor(db)
	now := time.Now().UTC()
	cases := []PurgeOptions{
		{},
		{ExpiredBefore: now, RevokedBefore: now},
		{ExpiredBefore: now.Add(time.Hour), RevokedBefore: now, ThrottleBefore: now},
	}
	for i, opts := range cases {
		if _, err := jan.Purge(ctx, opts); err == nil {
			t.Fatalf("case %d: invalid options accepted", i)
		}
	}
}

// TestJanitorPlatformSessionsAndThrottles verifies the janitor removes expired
// platform sessions and stale login-throttle rows, and that it has no access
// to tenant business tables.
func TestJanitorPlatformSessionsAndThrottles(t *testing.T) {
	ctx := context.Background()
	db := janitorDB(t, ctx)
	now := time.Now().UTC()
	owner, err := pgadapter.Open(ctx, throttleMigDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if _, err := owner.Pool().Exec(ctx, `INSERT INTO users (id, email, name, password_hash) VALUES ('u_jan_platform', 'janplatform@example.com', 'JanPlatform', 'x') ON CONFLICT (id) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	// Unique ids per run: the app role has no DELETE policy on platform_sessions
	// (the janitor is the only deleter), so fixtures cannot be reused.
	suffix := strconv.FormatInt(now.UnixNano(), 36)
	deadID, liveID := "pses_jan_dead_"+suffix, "pses_jan_live_"+suffix
	deadHash, liveHash := "hp_jan_dead_"+suffix, "hp_jan_live_"+suffix
	expired := now.Add(-90 * 24 * time.Hour)
	live := now.Add(24 * time.Hour)
	// platform_sessions has FORCE RLS with an INSERT policy keyed by the
	// transaction-local token hash setting, so each fixture row needs it set.
	for _, row := range []struct {
		id, hash string
		exp      time.Time
	}{
		{deadID, deadHash, expired},
		{liveID, liveHash, live},
	} {
		if err := owner.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
			if _, err := q.Exec(ctx, "SELECT set_config('app.platform_token_hash', $1, true)", row.hash); err != nil {
				return err
			}
			_, err := q.Exec(ctx, `INSERT INTO platform_sessions (id, user_id, token_hash, expires_at, created_at)
				VALUES ($1,'u_jan_platform',$2,$3,now())`, row.id, row.hash, row.exp)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Stale throttle row (window 90 days ago, no lock) and a fresh one.
	oldWindow := now.Add(-90 * 24 * time.Hour)
	oldKey, newKey := "jan_old_"+suffix, "jan_new_"+suffix
	if _, err := owner.Pool().Exec(ctx, `INSERT INTO login_throttles (key, failures, window_start, locked_until) VALUES ($1, 1, $2, NULL) ON CONFLICT (key) DO UPDATE SET window_start=EXCLUDED.window_start, locked_until=NULL`, oldKey, oldWindow); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Pool().Exec(ctx, `INSERT INTO login_throttles (key, failures, window_start, locked_until) VALUES ($1, 1, $2, NULL) ON CONFLICT (key) DO UPDATE SET window_start=EXCLUDED.window_start, locked_until=NULL`, newKey, now); err != nil {
		t.Fatal(err)
	}
	jan := NewJanitor(db)
	res, err := jan.Purge(ctx, PurgeOptions{
		ExpiredBefore:  now.Add(-30 * 24 * time.Hour),
		RevokedBefore:  now.Add(-30 * 24 * time.Hour),
		ThrottleBefore: now.Add(-30 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("purge: %v", err)
	}
	if res.PlatformSessions < 1 {
		t.Fatalf("platform sessions purged = %d, want the expired one", res.PlatformSessions)
	}
	if res.Throttles < 1 {
		t.Fatalf("throttles purged = %d, want the stale one", res.Throttles)
	}
	var n int
	// The SELECT policy exposes a platform session only when its token hash is
	// the transaction-local setting, so verify the live row the same way.
	if err := owner.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		if _, err := q.Exec(ctx, "SELECT set_config('app.platform_token_hash', $1, true)", liveHash); err != nil {
			return err
		}
		return q.QueryRow(ctx, `SELECT count(*) FROM platform_sessions WHERE id=$1`, liveID).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatal("live platform session deleted")
	}
	if err := owner.Pool().QueryRow(ctx, `SELECT count(*) FROM login_throttles WHERE key=$1`, newKey).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatal("fresh throttle row deleted")
	}
	// The maintenance role must not be able to read a tenant business table.
	if err := db.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		var x int
		return q.QueryRow(ctx, `SELECT count(*) FROM jobs`).Scan(&x)
	}); err == nil {
		t.Fatal("janitor can query the jobs table")
	}
	// It also cannot write business tables.
	if _, err := db.Pool().Exec(ctx, `DELETE FROM jobs`); err == nil {
		t.Fatal("janitor can delete jobs")
	}
}
