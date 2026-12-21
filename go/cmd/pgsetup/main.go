// Command pgsetup prepares a local PostgreSQL instance for tests: roles
// ios_migrator/ios_app and database interviewos. It is a development helper and
// is not part of the production API.
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/jackc/pgx/v5"
)

func main() {
	dsn := os.Getenv("PG_ADMIN_DSN")
	if dsn == "" {
		dsn = "postgres://postgres@127.0.0.1:55432/postgres?sslmode=disable"
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		log.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)

	steps := []string{
		`DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='ios_migrator') THEN CREATE ROLE ios_migrator LOGIN PASSWORD 'mig_pw'; END IF; END $$`,
		`DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='ios_app') THEN CREATE ROLE ios_app LOGIN PASSWORD 'app_pw'; END IF; END $$`,
		// ios_auth_lookup is a NOLOGIN role that owns the two narrow credential
		// lookup functions. FORCE RLS applies to the owner too, so the only way
		// to resolve a credential before a tenant transaction exists is a
		// BYPASSRLS role whose access is limited to those SECURITY DEFINER
		// functions. No login path or general query uses it.
		`DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='ios_auth_lookup') THEN CREATE ROLE ios_auth_lookup NOLOGIN; END IF; END $$`,
		`ALTER ROLE ios_auth_lookup NOSUPERUSER NOCREATEDB NOCREATEROLE BYPASSRLS`,
		// ios_outbox_dispatcher relays unpublished outbox rows across tenants.
		// It has no login and only outbox privileges (granted by migration 0008).
		`DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='ios_outbox_dispatcher') THEN CREATE ROLE ios_outbox_dispatcher LOGIN PASSWORD 'disp_pw'; END IF; END $$`,
		`ALTER ROLE ios_outbox_dispatcher LOGIN PASSWORD 'disp_pw' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS`,
		// ios_migrator must be able to transfer ownership of the lookup
		// functions to ios_auth_lookup.
		`GRANT ios_auth_lookup TO ios_migrator`,
		// Schema USAGE is owned by the database owner (pg_database_owner), so
		// the superuser grants it here rather than inside the migration.
		`GRANT USAGE ON SCHEMA public TO ios_auth_lookup`,
		`GRANT USAGE ON SCHEMA public TO ios_outbox_dispatcher`,
		// ios_janitor deletes expired/revoked sessions and stale login throttles
		// (migration 0018); it is not a login role for the API.
		`DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='ios_janitor') THEN CREATE ROLE ios_janitor LOGIN PASSWORD 'jan_pw'; END IF; END $$`,
		`ALTER ROLE ios_janitor LOGIN PASSWORD 'jan_pw' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS`,
		`GRANT USAGE ON SCHEMA public TO ios_janitor`,
		`ALTER ROLE ios_app NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS`,
		`DO $$ BEGIN IF NOT EXISTS (SELECT 1 FROM pg_database WHERE datname='interviewos') THEN PERFORM 1; END IF; END $$`,
	}
	for _, stmt := range steps {
		if _, err := conn.Exec(ctx, stmt); err != nil {
			log.Fatalf("step failed: %v\n%s", err, stmt)
		}
	}

	// CREATE DATABASE cannot run inside a transaction; run it standalone if absent.
	var exists bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname='interviewos')`).Scan(&exists); err != nil {
		log.Fatal(err)
	}
	if !exists {
		if _, err := conn.Exec(ctx, `CREATE DATABASE interviewos OWNER ios_migrator`); err != nil {
			log.Fatalf("create database: %v", err)
		}
		fmt.Println("created database interviewos")
	}

	// Schema USAGE grants are database-scoped, so they must be applied while
	// connected to the target database, not to the admin database.
	dbConn, err := pgx.Connect(ctx, "postgres://postgres@127.0.0.1:55432/interviewos?sslmode=disable")
	if err != nil {
		log.Fatalf("connect interviewos: %v", err)
	}
	defer dbConn.Close(ctx)
	for _, stmt := range []string{
		`GRANT USAGE ON SCHEMA public TO ios_auth_lookup`,
		`GRANT USAGE ON SCHEMA public TO ios_outbox_dispatcher`,
		`GRANT USAGE ON SCHEMA public TO ios_janitor`,
		`GRANT USAGE ON SCHEMA public TO ios_app`,
		// Workers connect as ios_app and SET ROLE to ios_outbox_dispatcher in
		// tests; production uses a dedicated dispatcher login.
		`GRANT ios_outbox_dispatcher TO ios_app`,
		// The maintenance command connects as ios_app and SET ROLE ios_janitor.
		`GRANT ios_janitor TO ios_app`,
	} {
		if _, err := dbConn.Exec(ctx, stmt); err != nil {
			log.Fatalf("grant in interviewos failed: %v\n%s", err, stmt)
		}
	}
	fmt.Println("pgsetup done")
}
