// Package postgres implements the Identity ports on PostgreSQL.
//
// This file holds the shared failed-login throttle used by multi-replica
// deployments. The key is an opaque hash supplied by the Identity service.
package postgres

import (
	"context"
	"time"

	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/jackc/pgx/v5"
)

// Throttle is a PostgreSQL-backed LoginThrottle shared by every API replica.
// Locking uses SELECT ... FOR UPDATE so concurrent failures from different
// replicas cannot lose updates.
type Throttle struct {
	db           *pgadapter.DB
	maxFailures  int
	window       time.Duration
	lockDuration time.Duration
}

// NewThrottle builds the shared throttle. Defaults match the in-memory policy
// (5 failures within 15 minutes locks for 15 minutes).
func NewThrottle(db *pgadapter.DB, maxFailures int, window, lockDuration time.Duration) *Throttle {
	if maxFailures <= 0 {
		maxFailures = 5
	}
	if window <= 0 {
		window = 15 * time.Minute
	}
	if lockDuration <= 0 {
		lockDuration = window
	}
	return &Throttle{db: db, maxFailures: maxFailures, window: window, lockDuration: lockDuration}
}

func (t *Throttle) Check(ctx context.Context, key string, now time.Time) (time.Duration, error) {
	var wait time.Duration
	err := t.db.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		var lockedUntil *time.Time
		err := q.QueryRow(ctx, `SELECT locked_until FROM login_throttles WHERE key=$1`, key).Scan(&lockedUntil)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if lockedUntil != nil && lockedUntil.After(now) {
			wait = lockedUntil.Sub(now)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return wait, nil
}

func (t *Throttle) RecordFailure(ctx context.Context, key string, now time.Time) error {
	return t.db.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		var failures int
		var windowStart time.Time
		var lockedUntil *time.Time
		err := q.QueryRow(ctx, `SELECT failures, window_start, locked_until FROM login_throttles WHERE key=$1 FOR UPDATE`, key).
			Scan(&failures, &windowStart, &lockedUntil)
		if pgadapter.IsNoRows(err) {
			_, err = q.Exec(ctx, `INSERT INTO login_throttles (key, failures, window_start, locked_until)
				VALUES ($1, 1, $2, NULL) ON CONFLICT (key) DO UPDATE SET failures = login_throttles.failures + 1`, key, now)
			return err
		}
		if err != nil {
			return err
		}
		// A lock that has already expired, or a window that has elapsed, starts
		// a fresh counter; otherwise the failure is added to the current window.
		expired := lockedUntil != nil && !lockedUntil.After(now)
		if expired || now.Sub(windowStart) > t.window {
			_, err = q.Exec(ctx, `UPDATE login_throttles SET failures=1, window_start=$2, locked_until=NULL WHERE key=$1`, key, now)
			return err
		}
		failures++
		var lock *time.Time
		if failures >= t.maxFailures {
			until := now.Add(t.lockDuration)
			lock = &until
		}
		_, err = q.Exec(ctx, `UPDATE login_throttles SET failures=$2, locked_until=$3 WHERE key=$1`, key, failures, lock)
		return err
	})
}

func (t *Throttle) Reset(ctx context.Context, key string) error {
	return t.db.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		_, err := q.Exec(ctx, `DELETE FROM login_throttles WHERE key=$1`, key)
		return err
	})
}

var _ identityapp.LoginThrottle = (*Throttle)(nil)
