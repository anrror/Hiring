// Package postgres is the PostgreSQL adapter for the Go modular monolith.
//
// It provides:
//   - DB: pgxpool wrapper with WithTenant (transaction-local app.tenant_id) and
//     WithTx (global tables / capability lookups);
//   - Migrate: applies migration files once each, with a schema_migrations table;
//   - repository adapters in sibling packages that implement domain ports.
//
// The application role (ios_app) is not the table owner and has no BYPASSRLS;
// PostgreSQL RLS is the database-side half of tenant isolation, while WithTenant
// plus repository tenant checks are the application-side half.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jackc/pgx/v5"
)

// Config is the PostgreSQL connection and pool configuration, loaded from the
// environment. The DSN must never be logged.
type Config struct {
	DSN              string
	MaxConns         int32
	MinConns         int32
	MaxConnLifetime  int32 // seconds
	StatementTimeout int32 // milliseconds
	ConnectTimeout   int32 // seconds
	AppRole          string
}

// ErrNotConfigured is returned when the adapter is used without a DSN.
var ErrNotConfigured = errors.New("postgres: DATABASE_URL is not configured")

// RequiredTenantGuards lists the safety checks the UnitOfWork must perform;
// documented here as executable intent and covered by integration tests.
var RequiredTenantGuards = []string{
	"set transaction-local app.tenant_id before any tenant table access",
	"application role is not table owner and lacks BYPASSRLS",
	"missing tenant setting returns zero rows / fails closed",
	"pool uses transaction mode: never a session-level tenant variable",
}

// Migrate applies SQL files in lexical order using the migrator connection. It
// tracks applied versions in schema_migrations and runs each file in its own
// transaction so a failed migration does not leave partial state.
func Migrate(ctx context.Context, dsn string, sqlFiles ...string) error {
	if dsn == "" {
		return ErrNotConfigured
	}
	if len(sqlFiles) == 0 {
		return errors.New("postgres: no migration files supplied")
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("postgres: connect migrator: %w", err)
	}
	defer conn.Close(ctx)
	// Serialize migration runs across processes: two CI jobs or pods applying
	// migrations concurrently would both read schema_migrations and race on DDL
	// (observed as intermittent "column already exists" failures). The session
	// advisory lock is released when the connection closes.
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext('interviewos_schema_migrations'))`); err != nil {
		return fmt.Errorf("postgres: acquire migration lock: %w", err)
	}
	defer func() {
		_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock(hashtext('interviewos_schema_migrations'))`)
	}()
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now())`); err != nil {
		return fmt.Errorf("postgres: create schema_migrations: %w", err)
	}
	for _, file := range sqlFiles {
		base := filepath.Base(file)
		var exists bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)`, base).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		body, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("postgres: read migration %s: %w", base, err)
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, string(body)); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("postgres: apply %s: %w", base, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, base); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	return nil
}
