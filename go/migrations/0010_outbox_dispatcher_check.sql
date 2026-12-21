-- 0009 was applied with WITH CHECK (published_at IS NULL), which prevents the
-- dispatcher from marking a row published (the new row no longer satisfies the
-- check). Replace the policy: the dispatcher may see only pending rows for
-- reading, but may update a pending row to any new state (published, attempts,
-- error). It still has privileges only on the outbox table.

BEGIN;

DROP POLICY IF EXISTS outbox_dispatcher_update ON outbox;
CREATE POLICY outbox_dispatcher_update ON outbox
  FOR UPDATE TO ios_outbox_dispatcher
  USING (published_at IS NULL)
  WITH CHECK (true);

COMMIT;
