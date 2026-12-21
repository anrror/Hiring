-- Credential lookup without bypassing RLS.
--
-- Login/authentication must resolve a token or API key to a tenant before a
-- tenant transaction can be opened. Instead of a BYPASSRLS role or a
-- SECURITY DEFINER function, the lookup is a narrow SELECT policy keyed by a
-- transaction-local setting:
--
--   BEGIN;
--   SELECT set_config('app.auth_token_hash', $1, true);
--   SELECT ... FROM auth_sessions WHERE token_hash = $1;   -- only that row visible
--   COMMIT;
--
-- This keeps RLS enforced for every query: the only row a session can read is
-- the one matching the hash it already possesses, and the normal
-- tenant_isolation policy still applies to all other access. The previous
-- SECURITY DEFINER functions are removed.

BEGIN;

DROP FUNCTION IF EXISTS auth_session_lookup(text);
DROP FUNCTION IF EXISTS api_key_lookup(text);

DROP POLICY IF EXISTS auth_session_lookup ON auth_sessions;
CREATE POLICY auth_session_lookup ON auth_sessions
  FOR SELECT
  USING (token_hash = current_setting('app.auth_token_hash', true));

DROP POLICY IF EXISTS api_key_lookup ON api_keys;
CREATE POLICY api_key_lookup ON api_keys
  FOR SELECT
  USING (key_hash = current_setting('app.auth_key_hash', true));

COMMIT;
