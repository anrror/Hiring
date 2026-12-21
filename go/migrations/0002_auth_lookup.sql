-- Auth capability lookups.
--
-- Login and bearer authentication must resolve a credential to a tenant BEFORE a
-- tenant-scoped transaction exists. Returning a row from auth_sessions/api_keys
-- across tenants would defeat RLS, so the lookup is exposed as a narrow
-- SECURITY DEFINER function that returns only the fields needed to establish the
-- session. The application then opens a tenant-scoped transaction and all
-- subsequent access is still governed by RLS.

BEGIN;

CREATE OR REPLACE FUNCTION auth_session_lookup(p_token_hash text)
RETURNS TABLE (id text, tenant_id text, user_id text, expires_at timestamptz, revoked_at timestamptz)
LANGUAGE sql
SECURITY DEFINER
SET search_path = public, pg_temp
AS $$
  SELECT s.id, s.tenant_id, s.user_id, s.expires_at, s.revoked_at
  FROM auth_sessions s
  WHERE s.token_hash = p_token_hash
  LIMIT 1;
$$;

CREATE OR REPLACE FUNCTION api_key_lookup(p_key_hash text)
RETURNS TABLE (
  id text, tenant_id text, name text, prefix text, key_hash text, scopes text[],
  expires_at timestamptz, revoked_at timestamptz, last_used_at timestamptz,
  created_by text, version integer, created_at timestamptz
)
LANGUAGE sql
SECURITY DEFINER
SET search_path = public, pg_temp
AS $$
  SELECT k.id, k.tenant_id, k.name, k.prefix, k.key_hash, k.scopes,
         k.expires_at, k.revoked_at, k.last_used_at, k.created_by, k.version, k.created_at
  FROM api_keys k
  WHERE k.key_hash = p_key_hash
  LIMIT 1;
$$;

-- The lookup functions must resolve a credential to a tenant before a tenant
-- transaction exists. FORCE RLS applies even to the table owner, so the
-- functions are owned by a dedicated NOLOGIN role with BYPASSRLS (created by
-- infrastructure). This is the only bypass in the schema and it is limited to
-- reading the minimal credential columns; no general query path uses it.
ALTER FUNCTION auth_session_lookup(text) OWNER TO ios_auth_lookup;
ALTER FUNCTION api_key_lookup(text) OWNER TO ios_auth_lookup;

REVOKE ALL ON FUNCTION auth_session_lookup(text) FROM PUBLIC;
REVOKE ALL ON FUNCTION api_key_lookup(text) FROM PUBLIC;

DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ios_app') THEN
    GRANT EXECUTE ON FUNCTION auth_session_lookup(text) TO ios_app;
    GRANT EXECUTE ON FUNCTION api_key_lookup(text) TO ios_app;
  END IF;
END $$;

COMMIT;
