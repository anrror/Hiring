-- Self-hosted payment records and an append-only ledger.
--
-- The Node product keeps payments (one successful payment per confirmed
-- payment intent), refunds and ledger_entries as the money trail behind an
-- invoice. The Go backend had payment intents and invoice marking but never
-- recorded a payment row, so a refund had nothing to point at and there was no
-- ledger. This migration adds those three tenant-scoped tables.
--
-- Amounts are integer fen (no floating point money). One payment per intent is
-- enforced by a unique index, so a double-confirm race cannot record two
-- payments. refunds can exceed nothing: the refund store locks the payment row
-- before summing earlier refunds, so the paid amount cannot be refunded twice
-- concurrently.
--
-- ledger_entries is append-only: ios_app has SELECT + INSERT only (no UPDATE,
-- no DELETE), matching the audit/consent discipline. refunds are also
-- append-only (no update/delete). payments are insert-only in practice; only
-- the status transition is not needed because a payment row means money was
-- received.

BEGIN;

CREATE TABLE IF NOT EXISTS payments (
  id         TEXT PRIMARY KEY,
  tenant_id  TEXT NOT NULL REFERENCES tenants(id),
  invoice_id TEXT NOT NULL REFERENCES invoices(id),
  intent_id  TEXT NOT NULL,
  amount_fen BIGINT NOT NULL CHECK (amount_fen > 0),
  method     TEXT NOT NULL DEFAULT 'bank_transfer',
  status     TEXT NOT NULL CHECK (status IN ('succeeded')),
  reference  TEXT,
  created_by TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_payments_intent ON payments (intent_id);
CREATE INDEX IF NOT EXISTS idx_payments_tenant_created ON payments (tenant_id, created_at DESC);

CREATE TABLE IF NOT EXISTS refunds (
  id         TEXT PRIMARY KEY,
  tenant_id  TEXT NOT NULL REFERENCES tenants(id),
  payment_id TEXT NOT NULL REFERENCES payments(id),
  amount_fen BIGINT NOT NULL CHECK (amount_fen > 0),
  reason     TEXT,
  created_by TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_refunds_tenant_created ON refunds (tenant_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_refunds_payment ON refunds (payment_id);

CREATE TABLE IF NOT EXISTS ledger_entries (
  id           TEXT PRIMARY KEY,
  tenant_id    TEXT NOT NULL REFERENCES tenants(id),
  entry_type   TEXT NOT NULL CHECK (entry_type IN ('payment','refund','invoice','adjustment')),
  amount_fen   BIGINT NOT NULL CHECK (amount_fen > 0),
  direction    TEXT NOT NULL CHECK (direction IN ('credit','debit')),
  reference    TEXT,
  metadata     JSONB NOT NULL DEFAULT '{}'::jsonb,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_ledger_tenant_created ON ledger_entries (tenant_id, created_at DESC);

ALTER TABLE payments ENABLE ROW LEVEL SECURITY;
ALTER TABLE payments FORCE ROW LEVEL SECURITY;
ALTER TABLE refunds ENABLE ROW LEVEL SECURITY;
ALTER TABLE refunds FORCE ROW LEVEL SECURITY;
ALTER TABLE ledger_entries ENABLE ROW LEVEL SECURITY;
ALTER TABLE ledger_entries FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON payments;
CREATE POLICY tenant_isolation ON payments
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

DROP POLICY IF EXISTS tenant_isolation ON refunds;
CREATE POLICY tenant_isolation ON refunds
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

DROP POLICY IF EXISTS tenant_isolation ON ledger_entries;
CREATE POLICY tenant_isolation ON ledger_entries
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ios_app') THEN
    GRANT SELECT, INSERT ON payments TO ios_app;
    GRANT SELECT, INSERT ON refunds TO ios_app;
    GRANT SELECT, INSERT ON ledger_entries TO ios_app;
  END IF;
END $$;

COMMIT;
