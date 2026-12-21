package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DB wraps the pgx pool and owns transaction/tenant-context handling.
//
// Every tenant-scoped operation runs inside a transaction with
// set_config('app.tenant_id', $1, true) applied. The transaction is stored in
// the context so nested repository calls in one request reuse the same
// transaction; a request-level transaction (opened by transport middleware)
// therefore makes all writes atomic and lets PostgreSQL RLS enforce isolation.
type DB struct {
	pool *pgxpool.Pool
}

// Querier is the query surface shared by *pgxpool.Pool and pgx.Tx.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Open creates a pool and verifies connectivity.
func Open(ctx context.Context, dsn string) (*DB, error) {
	if dsn == "" {
		return nil, ErrNotConfigured
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("postgres: parse dsn: %w", err)
	}
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.HealthCheckPeriod = 30 * time.Second
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("postgres: create pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: ping: %w", err)
	}
	return &DB{pool: pool}, nil
}

func (db *DB) Pool() *pgxpool.Pool { return db.pool }
func (db *DB) Close() {
	if db != nil && db.pool != nil {
		db.pool.Close()
	}
}
func (db *DB) Ping(ctx context.Context) error { return db.pool.Ping(ctx) }

// ErrCrossTenant signals a repository call that tried to use a transaction
// bound to a different tenant. It must never be swallowed as "not found".
var ErrCrossTenant = errors.New("postgres: repository tenant does not match transaction tenant")

type tenantTxKey struct{}

type tenantTx struct {
	tenantID string
	tx       pgx.Tx
}

// TenantTxFrom returns the transaction bound to ctx's tenant, if any. It is
// used by adapters for queries that cannot use a tenant-scoped path (for
// example audit chain locking is still tenant-scoped, so this is only for
// diagnostics/tests).
func TenantTxFrom(ctx context.Context) (pgx.Tx, string, bool) {
	t, ok := ctx.Value(tenantTxKey{}).(*tenantTx)
	if !ok || t == nil {
		return nil, "", false
	}
	return t.tx, t.tenantID, true
}

// WithTenant runs fn inside a transaction whose local setting is the supplied
// tenant. If ctx already carries a transaction for the same tenant, fn reuses
// it; if it carries a transaction for a different tenant, the call fails closed
// with ErrCrossTenant. This is the runtime half of tenant isolation; RLS is the
// database half.
func (db *DB) WithTenant(ctx context.Context, tenantID string, fn func(ctx context.Context, q Querier) error) error {
	if tenantID == "" {
		return errors.New("postgres: tenant id is required")
	}
	if existing, ok := ctx.Value(tenantTxKey{}).(*tenantTx); ok && existing != nil {
		if existing.tenantID != tenantID {
			return ErrCrossTenant
		}
		return fn(ctx, existing.tx)
	}
	tx, err := db.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback(context.Background())
			panic(p)
		}
	}()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenantID); err != nil {
		_ = tx.Rollback(context.Background())
		return err
	}
	bound := context.WithValue(ctx, tenantTxKey{}, &tenantTx{tenantID: tenantID, tx: tx})
	if err := fn(bound, tx); err != nil {
		_ = tx.Rollback(context.Background())
		return err
	}
	return tx.Commit(ctx)
}

// RunTenant is the request-scoped UnitOfWork entry point: it opens one
// transaction for the tenant, runs fn with that transaction in the context, and
// commits. All repositories and the outbox Append that use the same tenant
// context join this transaction, so aggregate writes and their domain events
// commit atomically. A panic rolls back before being re-panicked.
func (db *DB) RunTenant(ctx context.Context, tenantID string, fn func(ctx context.Context) error) error {
	return db.WithTenant(ctx, tenantID, func(ctx context.Context, _ Querier) error {
		return fn(ctx)
	})
}

// WithPlatform runs fn in a transaction that marks the session as a platform
// admin, allowing control-plane reads across tenants (see migration 0012).
// It must only be used by the platform-admin application service, which first
// verifies auth.PlatformGuard; no tenant-facing use case may call it.
func (db *DB) WithPlatform(ctx context.Context, fn func(ctx context.Context, q Querier) error) error {
	if existing, ok := ctx.Value(tenantTxKey{}).(*tenantTx); ok && existing != nil {
		return errors.New("postgres: platform transaction cannot run inside a tenant transaction")
	}
	tx, err := db.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback(context.Background())
			panic(p)
		}
	}()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.platform_admin', 'true', true)"); err != nil {
		_ = tx.Rollback(context.Background())
		return err
	}
	if err := fn(ctx, tx); err != nil {
		_ = tx.Rollback(context.Background())
		return err
	}
	return tx.Commit(ctx)
}

// WithTx runs fn in a transaction without setting a tenant. It is reserved for
// global tables (users) and capability lookups whose policy checks a separate
// transaction-local setting (session token hash / API key hash).
func (db *DB) WithTx(ctx context.Context, fn func(ctx context.Context, q Querier, tx pgx.Tx) error) error {
	if existing, ok := ctx.Value(tenantTxKey{}).(*tenantTx); ok && existing != nil {
		return fn(ctx, existing.tx, existing.tx)
	}
	tx, err := db.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback(context.Background())
			panic(p)
		}
	}()
	if err := fn(ctx, tx, tx); err != nil {
		_ = tx.Rollback(context.Background())
		return err
	}
	return tx.Commit(ctx)
}

// IsNoRows reports pgx.ErrNoRows.
func IsNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// IsUniqueViolation reports PostgreSQL unique_violation (SQLSTATE 23505).
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// IsForeignKeyViolation reports foreign_key_violation (23503).
func IsForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}
