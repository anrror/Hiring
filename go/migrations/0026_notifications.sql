-- Tenant-local notification outbox.
--
-- The product's notification surface is a local outbox, not a delivery
-- provider: "queued" means the message was recorded for a human to send via
-- the configured channel; a human marks it sent. No external email/IM call is
-- fabricated here. Recipients and message bodies are tenant-private (RLS), and
-- the audit chain records the queued/sent actions without copying the body.
--
-- The table mirrors the Node product's notifications table (channel, template,
-- to_email, subject, body, link, status, ref_type, ref_id, created_by).

BEGIN;

CREATE TABLE IF NOT EXISTS notifications (
  id         TEXT PRIMARY KEY,
  tenant_id  TEXT NOT NULL REFERENCES tenants(id),
  channel    TEXT NOT NULL DEFAULT 'local_outbox',
  template   TEXT NOT NULL,
  to_email   TEXT,
  subject    TEXT NOT NULL,
  body       TEXT NOT NULL,
  link       TEXT,
  status     TEXT NOT NULL CHECK (status IN ('queued','sent')),
  ref_type   TEXT,
  ref_id     TEXT,
  created_by TEXT,
  version    INTEGER NOT NULL DEFAULT 1,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  sent_at    TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_notifications_tenant_created ON notifications (tenant_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_notifications_ref ON notifications (tenant_id, ref_type, ref_id);

ALTER TABLE notifications ENABLE ROW LEVEL SECURITY;
ALTER TABLE notifications FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON notifications;
CREATE POLICY tenant_isolation ON notifications
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ios_app') THEN
    GRANT SELECT, INSERT, UPDATE, DELETE ON notifications TO ios_app;
  END IF;
END $$;

COMMIT;
