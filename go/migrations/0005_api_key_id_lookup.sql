-- API key revocation by id needs to resolve the key's tenant before a tenant
-- transaction exists. A narrow SELECT policy keyed by a transaction-local key
-- id exposes only that single row; all other access stays under tenant RLS.

BEGIN;

DROP POLICY IF EXISTS api_key_id_lookup ON api_keys;
CREATE POLICY api_key_id_lookup ON api_keys
  FOR SELECT
  USING (id = current_setting('app.auth_api_key_id', true));

COMMIT;
