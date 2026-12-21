-- Tenant-private Hiring Memory.
--
-- Memory is human-curated hiring knowledge (rubric standards, interview
-- principles, decision patterns, evidence rules, notes). It exists only to give
-- AI drafts tenant-specific context: it is written by recruiters/admins, never
-- learned from candidate data, and never decides a hiring outcome. Nodes are
-- tenant-scoped with RLS; the table also backs the "Hiring Brain" product area
-- described in the PRD.
--
-- A row is soft-deactivated (active=false) rather than deleted so the audit
-- chain and past AI runs can still reference it.

BEGIN;

CREATE TABLE IF NOT EXISTS hiring_memory (
  id          TEXT PRIMARY KEY,
  tenant_id   TEXT NOT NULL REFERENCES tenants(id),
  kind        TEXT NOT NULL CHECK (kind IN ('rubric_standard','interview_principle','decision_pattern','evidence_rule','note')),
  title       TEXT NOT NULL,
  content     TEXT NOT NULL,
  source_type TEXT NOT NULL DEFAULT 'manual',
  source_id   TEXT,
  active      BOOLEAN NOT NULL DEFAULT TRUE,
  created_by  TEXT,
  version     INTEGER NOT NULL DEFAULT 1,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_hiring_memory_tenant_created ON hiring_memory (tenant_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_hiring_memory_tenant_active ON hiring_memory (tenant_id, active, created_at ASC);

ALTER TABLE hiring_memory ENABLE ROW LEVEL SECURITY;
ALTER TABLE hiring_memory FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON hiring_memory;
CREATE POLICY tenant_isolation ON hiring_memory
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ios_app') THEN
    GRANT SELECT, INSERT, UPDATE, DELETE ON hiring_memory TO ios_app;
  END IF;
END $$;

COMMIT;
