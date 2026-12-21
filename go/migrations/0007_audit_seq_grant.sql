-- The audit seq column added in 0006 uses a BIGSERIAL sequence. The application
-- role inserts audit rows, so it must be able to draw sequence values. Only
-- USAGE on the sequence is granted (no ownership, no DDL).

BEGIN;

DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ios_app')
     AND to_regclass('public.audit_logs_seq_seq') IS NOT NULL THEN
    GRANT USAGE, SELECT ON SEQUENCE audit_logs_seq_seq TO ios_app;
  END IF;
END $$;

COMMIT;
