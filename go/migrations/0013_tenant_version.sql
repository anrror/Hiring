-- Optimistic locking for tenants.
--
-- The control-plane update (suspend/reactivate/close/assign-cell) is a
-- read-modify-write; without a version a concurrent admin action can silently
-- overwrite another. Add a version column; the repository updates with
-- WHERE version = expected and reports a conflict when no row matches.

BEGIN;

ALTER TABLE tenants ADD COLUMN IF NOT EXISTS version INTEGER NOT NULL DEFAULT 1;

-- Tenant writes remain bound to the tenant's own transaction (tenant_self RLS
-- policy). A platform admin changing tenant A opens a transaction for tenant A,
-- which is intentionally not a cross-tenant write path.
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ios_app') THEN
    GRANT SELECT, INSERT, UPDATE ON tenants TO ios_app;
  END IF;
END $$;

COMMIT;
