-- Outbox dispatcher role.
--
-- The outbox is a system table: a dispatcher must read unpublished rows across
-- tenants, deliver each envelope to its tenant-scoped consumer, and then mark it
-- published. The application role (ios_app) must NOT be able to read or mark
-- other tenants' outbox rows, so a separate role is created:
--
--   ios_outbox_dispatcher : LOGIN (loopback only in tests), grants SELECT,
--                           UPDATE on outbox only, no tenant tables.
--
-- The dispatcher never reads business tables; it only relays events. Consumers
-- still run under tenant RLS via the application role.

BEGIN;

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ios_outbox_dispatcher') THEN
    CREATE ROLE ios_outbox_dispatcher NOLOGIN;
  END IF;
END $$;

DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ios_outbox_dispatcher') THEN
    GRANT SELECT, UPDATE ON outbox TO ios_outbox_dispatcher;
  END IF;
END $$;

COMMIT;
