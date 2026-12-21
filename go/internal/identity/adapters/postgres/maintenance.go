package postgres

import (
	"context"
	"errors"
	"time"

	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/jackc/pgx/v5"
)

// Janitor deletes session and login-throttle rows that are already unusable.
//
// It must run with the dedicated ios_janitor role (migration 0018): the role
// has DELETE privileges plus RLS DELETE policies that expose only rows where
// expires_at < now() or revoked_at IS NOT NULL, and it has no SELECT policy on
// the session tables. The grace cutoffs below are applied by the query on top
// of that policy, so a compromised janitor credential still cannot delete a
// live session or read one.
type Janitor struct {
	db *pgadapter.DB
}

func NewJanitor(db *pgadapter.DB) *Janitor { return &Janitor{db: db} }

// PurgeOptions are the grace cutoffs. All three are required and must not be
// in the future; callers compute them from their retention policy.
type PurgeOptions struct {
	// ExpiredBefore deletes sessions whose expires_at is older than this time.
	ExpiredBefore time.Time
	// RevokedBefore deletes sessions revoked before this time (revoked sessions
	// that are still unexpired are deleted too once they are older than this).
	RevokedBefore time.Time
	// ThrottleBefore deletes login_throttles rows whose failure window started
	// before this time and whose lock (if any) has expired.
	ThrottleBefore time.Time
}

// PurgeResult reports how many rows were deleted from each table.
type PurgeResult struct {
	AuthSessions     int64
	PlatformSessions int64
	Throttles        int64
}

// Purge deletes dead rows in one transaction. A failure rolls back all three
// deletions, so a rerun is safe and counts are never partially reported.
func (j *Janitor) Purge(ctx context.Context, opts PurgeOptions) (PurgeResult, error) {
	if j == nil || j.db == nil {
		return PurgeResult{}, errors.New("identity: janitor database is not configured")
	}
	now := time.Now().UTC()
	for name, t := range map[string]time.Time{
		"ExpiredBefore": opts.ExpiredBefore, "RevokedBefore": opts.RevokedBefore, "ThrottleBefore": opts.ThrottleBefore,
	} {
		if t.IsZero() {
			return PurgeResult{}, errors.New("identity: PurgeOptions." + name + " is required")
		}
		if t.After(now) {
			return PurgeResult{}, errors.New("identity: PurgeOptions." + name + " must not be in the future")
		}
	}
	var res PurgeResult
	err := j.db.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		tag, err := q.Exec(ctx, `DELETE FROM auth_sessions
			WHERE expires_at < $1 OR (revoked_at IS NOT NULL AND revoked_at < $2)`, opts.ExpiredBefore, opts.RevokedBefore)
		if err != nil {
			return err
		}
		res.AuthSessions = tag.RowsAffected()
		tag, err = q.Exec(ctx, `DELETE FROM platform_sessions
			WHERE expires_at < $1 OR (revoked_at IS NOT NULL AND revoked_at < $2)`, opts.ExpiredBefore, opts.RevokedBefore)
		if err != nil {
			return err
		}
		res.PlatformSessions = tag.RowsAffected()
		tag, err = q.Exec(ctx, `DELETE FROM login_throttles
			WHERE window_start < $1 AND (locked_until IS NULL OR locked_until < now())`, opts.ThrottleBefore)
		if err != nil {
			return err
		}
		res.Throttles = tag.RowsAffected()
		return nil
	})
	if err != nil {
		return PurgeResult{}, err
	}
	return res, nil
}

var _ = pgadapter.IsNoRows
