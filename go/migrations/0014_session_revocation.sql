-- Server-side logout for tenant and platform sessions.
--
-- Logout previously only cleared the browser cookie; the session row stayed
-- valid until expiry, so a copied token kept working. Add narrow UPDATE
-- policies keyed by the transaction-local hash setting: the adapter can revoke
-- exactly the session it holds the token for and nothing else.

BEGIN;

-- Tenant sessions: lookup policy already exists (0004); add the revoke UPDATE.
DROP POLICY IF EXISTS auth_session_revoke ON auth_sessions;
CREATE POLICY auth_session_revoke ON auth_sessions
  FOR UPDATE
  USING (token_hash = current_setting('app.auth_token_hash', true))
  WITH CHECK (token_hash = current_setting('app.auth_token_hash', true));

-- Platform sessions: lookup/insert policies exist (0012); add revoke UPDATE.
DROP POLICY IF EXISTS platform_session_revoke ON platform_sessions;
CREATE POLICY platform_session_revoke ON platform_sessions
  FOR UPDATE
  USING (token_hash = current_setting('app.platform_token_hash', true))
  WITH CHECK (token_hash = current_setting('app.platform_token_hash', true));

DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ios_app') THEN
    GRANT UPDATE ON auth_sessions, platform_sessions TO ios_app;
  END IF;
END $$;

COMMIT;
