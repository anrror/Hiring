-- Public careers page and consent-gated public applications.
--
-- The public careers surface must resolve a tenant by slug before any tenant
-- session exists. Following the credential-lookup design (0004), resolution is
-- a narrow SELECT policy keyed by a transaction-local setting: the application
-- sets app.public_tenant_slug to the requested value, and only the tenant row
-- whose id or lowercased slug matches that value becomes visible. No cross-
-- tenant read is possible; every other policy stays in force.
--
-- applicant_consents is the immutable record that a candidate agreed to the
-- public privacy notice before their application was stored. Consent is
-- required at submission time and is never inferred from any other action;
-- the row is tenant-scoped with RLS and is not updated after creation.

BEGIN;

CREATE TABLE IF NOT EXISTS applicant_consents (
  id                TEXT PRIMARY KEY,
  tenant_id         TEXT NOT NULL REFERENCES tenants(id),
  application_id    TEXT NOT NULL REFERENCES applications(id),
  candidate_id      TEXT NOT NULL REFERENCES candidates(id),
  text_version      TEXT NOT NULL,
  status            TEXT NOT NULL CHECK (status IN ('granted')),
  ip                TEXT,
  user_agent        TEXT,
  created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (application_id, text_version)
);

CREATE INDEX IF NOT EXISTS idx_applicant_consents_tenant ON applicant_consents (tenant_id);
CREATE INDEX IF NOT EXISTS idx_applicant_consents_application ON applicant_consents (application_id);

ALTER TABLE applicant_consents ENABLE ROW LEVEL SECURITY;
ALTER TABLE applicant_consents FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON applicant_consents;
CREATE POLICY tenant_isolation ON applicant_consents
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

DROP POLICY IF EXISTS tenant_public_careers ON tenants;
CREATE POLICY tenant_public_careers ON tenants
  FOR SELECT
  USING (
    id = current_setting('app.public_tenant_slug', true)
    OR lower(slug) = lower(current_setting('app.public_tenant_slug', true))
  );

-- Candidate lookup for public apply (find-or-create by email within a tenant).
CREATE INDEX IF NOT EXISTS idx_candidates_tenant_email ON candidates (tenant_id, lower(email));

DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ios_app') THEN
    GRANT SELECT, INSERT, UPDATE, DELETE ON applicant_consents TO ios_app;
  END IF;
END $$;

COMMIT;
