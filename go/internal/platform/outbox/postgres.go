package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/jackc/pgx/v5"
)

// PostgresStore is the durable outbox on PostgreSQL.
//
// Two connections are expected in production:
//   - ctxDB / app DB: Append runs inside the caller's tenant transaction so the
//     outbox row commits atomically with the aggregate write; if no tenant
//     transaction is active a short one is opened.
//   - dispatchDB: a dispatcher-role connection that can read unpublished rows
//     across tenants and mark them published. The app role is deliberately
//     unable to do that (RLS); the dispatcher role is granted narrow privileges
//     by migration 0008.
//
// In tests both may be the same pool when it has the required privileges.
type PostgresStore struct {
	appDB      *postgres.DB
	dispatchDB *postgres.DB
}

func NewPostgresStore(appDB, dispatchDB *postgres.DB) *PostgresStore {
	if dispatchDB == nil {
		dispatchDB = appDB
	}
	return &PostgresStore{appDB: appDB, dispatchDB: dispatchDB}
}

func (s *PostgresStore) Append(ctx context.Context, entry Entry) error {
	if entry.TenantID == "" || entry.Name == "" {
		return errors.New("outbox: tenant and event name are required")
	}
	if entry.ID == "" {
		return errors.New("outbox: entry id is required")
	}
	return s.appDB.WithTenant(ctx, entry.TenantID, func(ctx context.Context, q postgres.Querier) error {
		metadata := "{}"
		if len(entry.Metadata) > 0 {
			raw, err := json.Marshal(entry.Metadata)
			if err != nil {
				return err
			}
			metadata = string(raw)
		}
		_, err := q.Exec(ctx, `INSERT INTO outbox (id, tenant_id, name, payload, occurred_at, metadata, created_at)
			VALUES ($1,$2,$3,$4::jsonb,$5,$6::jsonb, now())
			ON CONFLICT (id) DO NOTHING`,
			entry.ID, entry.TenantID, entry.Name, string(entry.Payload), entry.OccurredAt, metadata)
		return err
	})
}

// Pending returns unpublished, non-dead-lettered rows oldest-first. It does not
// lock rows; a multi-worker dispatcher should use Claim via Publisher.WithWorker
// so replicas do not deliver the same row.
func (s *PostgresStore) Pending(ctx context.Context, limit int) ([]Entry, error) {
	if limit <= 0 {
		limit = 100
	}
	var out []Entry
	err := s.dispatchDB.WithTx(ctx, func(ctx context.Context, q postgres.Querier, _ pgx.Tx) error {
		rows, err := q.Query(ctx, `SELECT id, tenant_id, name, payload, occurred_at, published_at, attempts, COALESCE(last_error, ''), metadata, dead_lettered_at IS NOT NULL
			FROM outbox WHERE published_at IS NULL AND dead_lettered_at IS NULL ORDER BY created_at ASC, id ASC LIMIT $1`, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e Entry
			var payload string
			var metadata []byte
			var publishedAt *time.Time
			var deadLettered bool
			if err := rows.Scan(&e.ID, &e.TenantID, &e.Name, &payload, &e.OccurredAt, &publishedAt, &e.Attempts, &e.LastError, &metadata, &deadLettered); err != nil {
				return err
			}
			e.Payload = []byte(payload)
			e.PublishedAt = publishedAt
			e.DeadLettered = deadLettered
			if len(metadata) > 0 {
				var meta map[string]string
				if err := json.Unmarshal(metadata, &meta); err == nil {
					e.Metadata = meta
				}
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("outbox: pending: %w", err)
	}
	return out, nil
}

// Claim atomically leases up to limit ready rows for workerID. The UPDATE wraps
// a SELECT ... FOR UPDATE SKIP LOCKED, so concurrent dispatchers take disjoint
// batches. A lease expires after `lease`, after which another worker may claim
// the row (crash recovery). Rows not yet visible under the dispatcher RLS
// policy (published/not-pending) cannot be claimed.
func (s *PostgresStore) Claim(ctx context.Context, workerID string, lease time.Duration, limit int) ([]Entry, error) {
	if limit <= 0 {
		limit = 100
	}
	if lease <= 0 {
		lease = 30 * time.Second
	}
	if workerID == "" {
		return nil, errors.New("outbox: worker id is required for claim")
	}
	var out []Entry
	err := s.dispatchDB.WithTx(ctx, func(ctx context.Context, q postgres.Querier, _ pgx.Tx) error {
		rows, err := q.Query(ctx, `
			WITH ready AS (
				SELECT id FROM outbox
				WHERE published_at IS NULL AND dead_lettered_at IS NULL
				  AND (locked_until IS NULL OR locked_until < now())
				ORDER BY created_at ASC, id ASC
				FOR UPDATE SKIP LOCKED
				LIMIT $1
			)
			UPDATE outbox o
			SET locked_until = now() + make_interval(secs => $2), locked_by = $3
			FROM ready
			WHERE o.id = ready.id
			RETURNING o.id, o.tenant_id, o.name, o.payload, o.occurred_at, o.published_at, o.attempts,
			          COALESCE(o.last_error, ''), o.metadata, o.dead_lettered_at IS NOT NULL`,
			limit, lease.Seconds(), workerID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e Entry
			var payload string
			var metadata []byte
			var publishedAt *time.Time
			var deadLettered bool
			if err := rows.Scan(&e.ID, &e.TenantID, &e.Name, &payload, &e.OccurredAt, &publishedAt, &e.Attempts, &e.LastError, &metadata, &deadLettered); err != nil {
				return err
			}
			e.Payload = []byte(payload)
			e.PublishedAt = publishedAt
			e.DeadLettered = deadLettered
			if len(metadata) > 0 {
				var meta map[string]string
				if err := json.Unmarshal(metadata, &meta); err == nil {
					e.Metadata = meta
				}
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("outbox: claim: %w", err)
	}
	return out, nil
}

// DeadLetter marks a row as permanently failed and releases its lease. The row
// is retained for inspection and is never returned by Pending/Claim.
func (s *PostgresStore) DeadLetter(ctx context.Context, id, reason string) error {
	tenant, err := s.tenantFor(ctx, id)
	if err != nil {
		return err
	}
	return s.dispatchDB.WithTenant(ctx, tenant, func(ctx context.Context, q postgres.Querier) error {
		_, err := q.Exec(ctx, `UPDATE outbox SET dead_lettered_at = now(), attempts = attempts + 1,
			last_error = $2, locked_until = NULL, locked_by = NULL WHERE id = $1`, id, reason)
		return err
	})
}

// DeadLetters returns permanently failed rows, oldest first, for operator
// inspection. Applications and dispatchers never read them automatically.
func (s *PostgresStore) DeadLetters(ctx context.Context, limit int) ([]Entry, error) {
	if limit <= 0 {
		limit = 100
	}
	var out []Entry
	err := s.dispatchDB.WithTx(ctx, func(ctx context.Context, q postgres.Querier, _ pgx.Tx) error {
		rows, err := q.Query(ctx, `SELECT id, tenant_id, name, payload, occurred_at, published_at, attempts, COALESCE(last_error, ''), metadata
			FROM outbox WHERE dead_lettered_at IS NOT NULL ORDER BY dead_lettered_at ASC, id ASC LIMIT $1`, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e Entry
			var payload string
			var metadata []byte
			var publishedAt *time.Time
			if err := rows.Scan(&e.ID, &e.TenantID, &e.Name, &payload, &e.OccurredAt, &publishedAt, &e.Attempts, &e.LastError, &metadata); err != nil {
				return err
			}
			e.Payload = []byte(payload)
			e.PublishedAt = publishedAt
			e.DeadLettered = true
			if len(metadata) > 0 {
				var meta map[string]string
				if err := json.Unmarshal(metadata, &meta); err == nil {
					e.Metadata = meta
				}
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("outbox: dead letters: %w", err)
	}
	return out, nil
}

// RequeueDeadLetter makes a dead-lettered row deliverable again with a fresh
// attempt budget. It is an operator action after fixing the downstream
// consumer; the row keeps its payload and metadata.
func (s *PostgresStore) RequeueDeadLetter(ctx context.Context, id string) error {
	tenant, err := s.tenantFor(ctx, id)
	if err != nil {
		return err
	}
	return s.dispatchDB.WithTenant(ctx, tenant, func(ctx context.Context, q postgres.Querier) error {
		tag, err := q.Exec(ctx, `UPDATE outbox SET dead_lettered_at = NULL, attempts = 0, last_error = NULL,
			locked_until = NULL, locked_by = NULL WHERE id = $1 AND dead_lettered_at IS NOT NULL`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("outbox: entry %s is not dead-lettered", id)
		}
		return nil
	})
}

// PendingCount returns the number of rows awaiting delivery (excluding
// dead-lettered rows) for the queue-depth gauge. It uses the dispatcher role,
// whose SELECT policy exposes only pending rows.
func (s *PostgresStore) PendingCount(ctx context.Context) (int, error) {
	var n int
	err := s.dispatchDB.WithTx(ctx, func(ctx context.Context, q postgres.Querier, _ pgx.Tx) error {
		return q.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE published_at IS NULL AND dead_lettered_at IS NULL`).Scan(&n)
	})
	if err != nil {
		return 0, fmt.Errorf("outbox: pending count: %w", err)
	}
	return n, nil
}

func (s *PostgresStore) MarkPublished(ctx context.Context, id string) error {
	tenant, err := s.tenantFor(ctx, id)
	if err != nil {
		return err
	}
	return s.dispatchDB.WithTenant(ctx, tenant, func(ctx context.Context, q postgres.Querier) error {
		_, err := q.Exec(ctx, `UPDATE outbox SET published_at = now(), locked_until = NULL, locked_by = NULL WHERE id = $1`, id)
		return err
	})
}

func (s *PostgresStore) MarkFailed(ctx context.Context, id, reason string) error {
	tenant, err := s.tenantFor(ctx, id)
	if err != nil {
		return err
	}
	return s.dispatchDB.WithTenant(ctx, tenant, func(ctx context.Context, q postgres.Querier) error {
		_, err := q.Exec(ctx, `UPDATE outbox SET attempts = attempts + 1, last_error = $2, locked_until = NULL, locked_by = NULL WHERE id = $1`, id, reason)
		return err
	})
}

// tenantFor resolves the owning tenant of an outbox row. The dispatcher may
// read pending rows across tenants; once it knows the tenant it marks the row
// inside that tenant's transaction, so normal tenant_isolation RLS applies to
// the update as well (no global write path).
func (s *PostgresStore) tenantFor(ctx context.Context, id string) (string, error) {
	var tenant string
	err := s.dispatchDB.WithTx(ctx, func(ctx context.Context, q postgres.Querier, _ pgx.Tx) error {
		err := q.QueryRow(ctx, `SELECT tenant_id FROM outbox WHERE id = $1`, id).Scan(&tenant)
		if postgres.IsNoRows(err) {
			return fmt.Errorf("outbox: entry %s not found", id)
		}
		return err
	})
	if err != nil {
		return "", err
	}
	return tenant, nil
}
