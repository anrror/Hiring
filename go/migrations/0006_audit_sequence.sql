-- Audit ordering must be insertion order, not timestamp order: multiple events
-- can share the same millisecond (fixed clock or fast bursts), and the hash
-- chain links each entry to the previous *inserted* one. ORDER BY occurred_at
-- alone is non-deterministic and can produce a false "broken chain".
--
-- A monotonic sequence column gives the chain a stable total order. Appends
-- never set it; the database assigns it.

BEGIN;

ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS seq BIGSERIAL;
CREATE INDEX IF NOT EXISTS idx_audit_tenant_seq ON audit_logs (tenant_id, seq DESC);

COMMIT;
