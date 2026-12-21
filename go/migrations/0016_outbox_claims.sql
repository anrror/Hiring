-- Outbox worker claims, leases and dead-lettering.
--
-- Until now the dispatcher read pending rows without locking them, so two API
-- replicas running a dispatcher could both deliver the same row. Add:
--   * locked_until / locked_by : a short lease set by Claim (FOR UPDATE SKIP
--     LOCKED) so worker pools do not double-deliver;
--   * dead_lettered_at        : rows that exceeded the retry budget are kept for
--     inspection instead of being retried forever;
--   * an index for the per-tenant ordered claim query.
--
-- The dispatcher role already has SELECT/UPDATE on outbox (migrations 0008-0010)
-- and its SELECT policy only exposes unpublished rows, so no new privilege is
-- required.

BEGIN;

ALTER TABLE outbox ADD COLUMN IF NOT EXISTS locked_until    TIMESTAMPTZ;
ALTER TABLE outbox ADD COLUMN IF NOT EXISTS locked_by       TEXT;
ALTER TABLE outbox ADD COLUMN IF NOT EXISTS dead_lettered_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_outbox_claim
  ON outbox (tenant_id, created_at, id)
  WHERE published_at IS NULL AND dead_lettered_at IS NULL;

COMMIT;
