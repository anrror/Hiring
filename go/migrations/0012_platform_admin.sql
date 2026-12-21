-- Platform administration support.
--
-- Tenant control-plane operations (create/list/suspend tenants) must work
-- across tenants, while tenant-facing use cases stay under RLS. The platform
-- admin is a separate identity:
--
--   * users.platform_admin marks an operator account. It has no membership and
--     therefore cannot use tenant use cases (auth.Guard rejects it).
--   * platform_sessions stores sessions for operator accounts. They are not
--     tenant-scoped, so a separate table is used; access is limited to a hash
--     lookup policy and insert.
--   * tenants gets a platform-admin SELECT policy keyed by the transaction-local
--     setting app.platform_admin. Regular tenant requests never set it.
--
-- Writes to a tenant row still run in that tenant's transaction (tenant_self
-- policy), so there is no general cross-tenant write path.

BEGIN;

ALTER TABLE users ADD COLUMN IF NOT EXISTS platform_admin BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE IF NOT EXISTS platform_sessions (
  id         TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES users(id),
  token_hash TEXT NOT NULL UNIQUE,
  expires_at TIMESTAMPTZ NOT NULL,
  revoked_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE platform_sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE platform_sessions FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS platform_session_lookup ON platform_sessions;
CREATE POLICY platform_session_lookup ON platform_sessions
  FOR SELECT
  USING (token_hash = current_setting('app.platform_token_hash', true));

-- The application inserts platform sessions through a short transaction that
-- sets app.platform_token_hash; the INSERT policy only requires the incoming
-- token hash to match the setting, so a session can only be created for the
-- token being issued.
DROP POLICY IF EXISTS platform_session_insert ON platform_sessions;
CREATE POLICY platform_session_insert ON platform_sessions
  FOR INSERT
  WITH CHECK (token_hash = current_setting('app.platform_token_hash', true));

DROP POLICY IF EXISTS tenant_platform_admin ON tenants;
CREATE POLICY tenant_platform_admin ON tenants
  FOR SELECT
  USING (current_setting('app.platform_admin', true) = 'true');

DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ios_app') THEN
    GRANT SELECT, INSERT ON platform_sessions TO ios_app;
    GRANT SELECT ON tenants TO ios_app;
  END IF;
END $$;

COMMIT;
