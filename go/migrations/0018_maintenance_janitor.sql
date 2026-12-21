-- Dead-session and stale-login-throttle cleanup.
--
-- auth_sessions and platform_sessions accumulate one row per login forever:
-- logout only marks revoked_at, and nothing deletes rows that are already
-- expired. login_throttles keeps a row per account/tenant pair. A maintenance
-- job must delete these rows across tenants without gaining access to live
-- credentials.
--
-- A dedicated role ios_janitor gets SELECT+DELETE on the two session tables and
-- on login_throttles. RLS policies for the role expose only rows that are
-- already dead (expired or revoked), so even with SELECT it cannot read a live
-- session. The purge query additionally applies grace cutoffs (expired more
-- than N days ago, revoked more than M days ago). The role has no privileges on
-- tenant business tables.
--
-- Infrastructure creates the login role (see cmd/pgsetup for tests); this
-- migration ensures the role exists and grants the narrow privileges.

BEGIN;

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ios_janitor') THEN
    CREATE ROLE ios_janitor NOLOGIN;
  END IF;
END $$;

DROP POLICY IF EXISTS auth_session_janitor_select ON auth_sessions;
CREATE POLICY auth_session_janitor_select ON auth_sessions
  FOR SELECT TO ios_janitor
  USING (expires_at < now() OR revoked_at IS NOT NULL);

DROP POLICY IF EXISTS auth_session_janitor_delete ON auth_sessions;
CREATE POLICY auth_session_janitor_delete ON auth_sessions
  FOR DELETE TO ios_janitor
  USING (expires_at < now() OR revoked_at IS NOT NULL);

DROP POLICY IF EXISTS platform_session_janitor_select ON platform_sessions;
CREATE POLICY platform_session_janitor_select ON platform_sessions
  FOR SELECT TO ios_janitor
  USING (expires_at < now() OR revoked_at IS NOT NULL);

DROP POLICY IF EXISTS platform_session_janitor_delete ON platform_sessions;
CREATE POLICY platform_session_janitor_delete ON platform_sessions
  FOR DELETE TO ios_janitor
  USING (expires_at < now() OR revoked_at IS NOT NULL);

DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ios_janitor') THEN
    GRANT SELECT, DELETE ON auth_sessions, platform_sessions, login_throttles TO ios_janitor;
  END IF;
END $$;

COMMIT;
