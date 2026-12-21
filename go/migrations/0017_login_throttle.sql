-- Failed-login throttling.
--
-- Repeated failed logins to one account/tenant pair must lock further attempts
-- for a cooldown period instead of allowing unlimited password guessing. In a
-- multi-replica deployment the failure counters must be shared, so they live in
-- PostgreSQL rather than process memory.
--
-- The key is a SHA-256 hash of (scope, tenant, email) computed by the Identity
-- service; this table never stores an email address, and it is not tenant
-- scoped (a login happens before a tenant session exists). It is a global
-- credential-safety table like users, with no business content.

BEGIN;

CREATE TABLE IF NOT EXISTS login_throttles (
  key           TEXT PRIMARY KEY,
  failures      INTEGER NOT NULL DEFAULT 0 CHECK (failures >= 0),
  window_start  TIMESTAMPTZ NOT NULL,
  locked_until  TIMESTAMPTZ
);

DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ios_app') THEN
    GRANT SELECT, INSERT, UPDATE, DELETE ON login_throttles TO ios_app;
  END IF;
END $$;

COMMIT;
