-- Outbox RLS for the dispatcher.
--
-- The outbox table is tenant-scoped (tenant_isolation policy) and FORCE RLS is
-- enabled, so even a role with SELECT/UPDATE grants sees nothing without a
-- tenant context. The dispatcher must read unpublished rows across tenants;
-- that is its entire purpose and it has no privileges on business tables.
--
-- Instead of weakening tenant_isolation, add policies scoped to the dispatcher
-- role:
--   * SELECT pending rows (published_at IS NULL) — no access to published data
--   * UPDATE published_at / attempts / last_error only via the same predicate
--
-- The application role (ios_app) remains bound to tenant_isolation only, so it
-- still cannot read or mark other tenants' outbox rows.

BEGIN;

DROP POLICY IF EXISTS outbox_dispatcher_select ON outbox;
CREATE POLICY outbox_dispatcher_select ON outbox
  FOR SELECT TO ios_outbox_dispatcher
  USING (published_at IS NULL);

-- The dispatcher must be able to set published_at (and record attempts/errors)
-- on rows that are currently pending. UPDATE needs a permissive new-row check;
-- the dispatcher still has no privileges on business tables.
DROP POLICY IF EXISTS outbox_dispatcher_update ON outbox;
CREATE POLICY outbox_dispatcher_update ON outbox
  FOR UPDATE TO ios_outbox_dispatcher
  USING (published_at IS NULL)
  WITH CHECK (true);

-- Marking published must be visible afterwards for the dispatcher's own
-- bookkeeping; the SELECT policy intentionally only exposes pending rows, so
-- UPDATE ... RETURNING and follow-up reads on published rows return nothing,
-- which is fine for the drain loop.

COMMIT;
