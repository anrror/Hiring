-- Outbox event attribution.
--
-- Domain events are written to the outbox inside the business transaction and
-- delivered asynchronously. The HTTP principal is gone by the time a consumer
-- processes the event, so actor attribution must travel with the row. Add a
-- metadata column carrying actor_type/actor_id (and any future correlation id).
--
-- The dispatcher role already has row access from migration 0009; the new
-- column carries no additional privilege.

BEGIN;

ALTER TABLE outbox ADD COLUMN IF NOT EXISTS metadata JSONB NOT NULL DEFAULT '{}';

COMMIT;
