-- Billing persistence additions.
--
-- The schema originally had usage_events, invoices and payment_intents, but no
-- subscriptions or quota policy tables, and payment intents had no version
-- column for optimistic locking. The billing service also needs to reload
-- subscriptions, invoices and intents; without persistence all three were
-- process-local.

BEGIN;

CREATE TABLE IF NOT EXISTS subscriptions (
  id           TEXT PRIMARY KEY,
  tenant_id    TEXT NOT NULL REFERENCES tenants(id),
  plan_id      TEXT NOT NULL,
  cycle        TEXT NOT NULL CHECK (cycle IN ('monthly','annual')),
  status       TEXT NOT NULL CHECK (status IN ('active','cancelled')),
  started_at   TIMESTAMPTZ NOT NULL,
  renews_at    TIMESTAMPTZ,
  cancelled_at TIMESTAMPTZ,
  version      INTEGER NOT NULL DEFAULT 1,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_subscriptions_tenant ON subscriptions (tenant_id, created_at DESC);

-- Quota policy per tenant. A tenant without a row has no enforced quota
-- (CheckQuota returns nil), matching the service default.
CREATE TABLE IF NOT EXISTS quota_policies (
  tenant_id      TEXT PRIMARY KEY REFERENCES tenants(id),
  included_hours DOUBLE PRECISION NOT NULL CHECK (included_hours >= 0),
  mode           TEXT NOT NULL CHECK (mode IN ('soft','hard')),
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE payment_intents ADD COLUMN IF NOT EXISTS version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS version INTEGER NOT NULL DEFAULT 1;

DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['subscriptions','quota_policies'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('DROP POLICY IF EXISTS tenant_isolation ON %I', t);
    EXECUTE format(
      'CREATE POLICY tenant_isolation ON %I USING (tenant_id = current_setting(''app.tenant_id'', true)) WITH CHECK (tenant_id = current_setting(''app.tenant_id'', true))',
      t
    );
  END LOOP;
END $$;

DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ios_app') THEN
    GRANT SELECT, INSERT, UPDATE, DELETE ON subscriptions, quota_policies TO ios_app;
  END IF;
END $$;

COMMIT;
