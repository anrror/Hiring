//go:build pgtest

// Package pgtest provides helpers for tests that require a real PostgreSQL
// instance (RLS, migrations, UnitOfWork). It is compiled only with -tags pgtest
// so the default build has no database dependency. Set PG_TEST_DSN to a
// superuser/migrator connection; tests skip when it is unset.
package pgtest

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// DSN returns the test DSN or skips the test.
func DSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("PG_TEST_DSN")
	if dsn == "" {
		t.Skip("PG_TEST_DSN not set; skipping PostgreSQL integration test")
	}
	return dsn
}

// Pool connects a pool for the given DSN.
func Pool(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(context.Background()); err != nil {
		t.Fatalf("ping: %v", err)
	}
	return pool
}
