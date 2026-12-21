-- InterviewOS PostgreSQL schema: tenant-scoped tables with mandatory tenant_id,
-- row-level security, append-only audit, and a transactional outbox.
--
-- Roles assumed:
--   ios_migrator : owns objects, runs migrations (never used by the app)
--   ios_app      : application role, NOT table owner, NOT BYPASSRLS
--
-- Search path is fixed. Every application transaction must run:
--   SET LOCAL app.tenant_id = '<tenant uuid>';
-- before touching tenant tables. RLS policies use current_setting(..., true).

BEGIN;

-- ---------- Tenant ----------
CREATE TABLE IF NOT EXISTS tenants (
  id           TEXT PRIMARY KEY,
  slug         TEXT NOT NULL UNIQUE,
  name         TEXT NOT NULL,
  status       TEXT NOT NULL CHECK (status IN ('active','suspended','closed')),
  isolation    TEXT NOT NULL CHECK (isolation IN ('pooled','bridge','silo')),
  region       TEXT NOT NULL,
  home_cell    TEXT,
  key_ref      TEXT,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ---------- Identity ----------
CREATE TABLE IF NOT EXISTS users (
  id            TEXT PRIMARY KEY,
  email         TEXT NOT NULL UNIQUE,
  name          TEXT NOT NULL,
  password_hash TEXT NOT NULL,
  active        BOOLEAN NOT NULL DEFAULT TRUE,
  mfa_enabled   BOOLEAN NOT NULL DEFAULT FALSE,
  mfa_secret    TEXT,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS memberships (
  id         TEXT PRIMARY KEY,
  tenant_id  TEXT NOT NULL REFERENCES tenants(id),
  user_id    TEXT NOT NULL REFERENCES users(id),
  role       TEXT NOT NULL CHECK (role IN ('admin','recruiter','interviewer','observer','auditor')),
  active     BOOLEAN NOT NULL DEFAULT TRUE,
  version    INTEGER NOT NULL DEFAULT 1,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, user_id)
);

CREATE TABLE IF NOT EXISTS api_keys (
  id           TEXT PRIMARY KEY,
  tenant_id    TEXT NOT NULL REFERENCES tenants(id),
  name         TEXT NOT NULL,
  prefix       TEXT NOT NULL,
  key_hash     TEXT NOT NULL UNIQUE,
  scopes       TEXT[] NOT NULL,
  expires_at   TIMESTAMPTZ,
  revoked_at   TIMESTAMPTZ,
  last_used_at TIMESTAMPTZ,
  created_by   TEXT NOT NULL,
  version      INTEGER NOT NULL DEFAULT 1,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS auth_sessions (
  id         TEXT PRIMARY KEY,
  tenant_id  TEXT NOT NULL REFERENCES tenants(id),
  user_id    TEXT NOT NULL REFERENCES users(id),
  token_hash TEXT NOT NULL UNIQUE,
  expires_at TIMESTAMPTZ NOT NULL,
  revoked_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ---------- Recruiting ----------
CREATE TABLE IF NOT EXISTS jobs (
  id               TEXT PRIMARY KEY,
  tenant_id        TEXT NOT NULL REFERENCES tenants(id),
  title            TEXT NOT NULL,
  dept             TEXT,
  location         TEXT,
  headcount        INTEGER NOT NULL CHECK (headcount > 0),
  salary_min       BIGINT,
  salary_max       BIGINT,
  jd               TEXT,
  requirements     TEXT[] NOT NULL DEFAULT '{}',
  status           TEXT NOT NULL CHECK (status IN ('draft','pending_approval','approved','recruiting','paused','closed')),
  rubric_id        TEXT,
  created_by       TEXT NOT NULL,
  version          INTEGER NOT NULL DEFAULT 1,
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS candidates (
  id          TEXT PRIMARY KEY,
  tenant_id   TEXT NOT NULL REFERENCES tenants(id),
  name        TEXT NOT NULL,
  email       TEXT,
  phone       TEXT,
  source      TEXT,
  resume_text TEXT,
  version     INTEGER NOT NULL DEFAULT 1,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS applications (
  id           TEXT PRIMARY KEY,
  tenant_id    TEXT NOT NULL REFERENCES tenants(id),
  job_id       TEXT NOT NULL REFERENCES jobs(id),
  candidate_id TEXT NOT NULL REFERENCES candidates(id),
  stage        TEXT NOT NULL CHECK (stage IN ('new','screening','interview','offer','hired','rejected')),
  source       TEXT,
  version      INTEGER NOT NULL DEFAULT 1,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, job_id, candidate_id)
);

CREATE TABLE IF NOT EXISTS offers (
  id             TEXT PRIMARY KEY,
  tenant_id      TEXT NOT NULL REFERENCES tenants(id),
  application_id TEXT NOT NULL REFERENCES applications(id),
  status         TEXT NOT NULL CHECK (status IN ('draft','pending_approval','approved','sent','accepted','declined','withdrawn')),
  base_salary    BIGINT NOT NULL CHECK (base_salary > 0),
  bonus_months   INTEGER NOT NULL DEFAULT 0 CHECK (bonus_months BETWEEN 0 AND 12),
  equity         TEXT,
  start_date     TEXT,
  created_by     TEXT NOT NULL,
  submitted_by   TEXT,
  approved_by    TEXT,
  sent_at        TIMESTAMPTZ,
  accepted_at    TIMESTAMPTZ,
  declined_at    TIMESTAMPTZ,
  version        INTEGER NOT NULL DEFAULT 1,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ---------- Interview / Evidence ----------
CREATE TABLE IF NOT EXISTS rubrics (
  id          TEXT PRIMARY KEY,
  tenant_id   TEXT NOT NULL REFERENCES tenants(id),
  name        TEXT NOT NULL,
  description TEXT,
  versions    JSONB NOT NULL DEFAULT '[]',
  version     INTEGER NOT NULL DEFAULT 1,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS interview_sessions (
  id           TEXT PRIMARY KEY,
  tenant_id    TEXT NOT NULL REFERENCES tenants(id),
  title        TEXT NOT NULL,
  job_id       TEXT,
  candidate_id TEXT NOT NULL,
  interviewer  TEXT NOT NULL,
  status       TEXT NOT NULL CHECK (status IN ('created','consented','in_review','completed','cancelled')),
  rubric_id    TEXT,
  consent      JSONB NOT NULL DEFAULT '{"state":"none","scopes":{}}',
  observers    TEXT[] NOT NULL DEFAULT '{}',
  manual_mode  BOOLEAN NOT NULL DEFAULT FALSE,
  version      INTEGER NOT NULL DEFAULT 1,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS evaluations (
  id            TEXT PRIMARY KEY,
  tenant_id     TEXT NOT NULL REFERENCES tenants(id),
  session_id    TEXT NOT NULL,
  rubric_id     TEXT,
  rubric_vers   INTEGER,
  status        TEXT NOT NULL CHECK (status IN ('draft','in_review','submitted')),
  items         JSONB NOT NULL DEFAULT '[]',
  summary       TEXT,
  submitted_by  TEXT,
  submitted_at  TIMESTAMPTZ,
  version       INTEGER NOT NULL DEFAULT 1,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ---------- Agent ----------
CREATE TABLE IF NOT EXISTS agent_runs (
  id                TEXT PRIMARY KEY,
  tenant_id         TEXT NOT NULL REFERENCES tenants(id),
  kind              TEXT NOT NULL,
  status            TEXT NOT NULL CHECK (status IN ('running','completed','failed','approved','rejected')),
  input_ref         TEXT NOT NULL,
  output_ref        TEXT,
  output_json       TEXT,
  steps             JSONB NOT NULL DEFAULT '[]',
  model             TEXT,
  provider          TEXT,
  needs_approval    BOOLEAN NOT NULL DEFAULT TRUE,
  created_by        TEXT NOT NULL,
  approved_by       TEXT,
  rejected_by       TEXT,
  decision_at       TIMESTAMPTZ,
  prompt_tokens     INTEGER NOT NULL DEFAULT 0,
  completion_tokens INTEGER NOT NULL DEFAULT 0,
  version           INTEGER NOT NULL DEFAULT 1,
  created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ---------- Billing / Metering ----------
CREATE TABLE IF NOT EXISTS usage_events (
  id              TEXT PRIMARY KEY,
  tenant_id       TEXT NOT NULL REFERENCES tenants(id),
  metric          TEXT NOT NULL,
  quantity        DOUBLE PRECISION NOT NULL CHECK (quantity >= 0),
  unit            TEXT,
  source          TEXT,
  ref_type        TEXT,
  ref_id          TEXT,
  idempotency_key TEXT NOT NULL,
  occurred_at     TIMESTAMPTZ NOT NULL,
  UNIQUE (tenant_id, idempotency_key)
);

CREATE TABLE IF NOT EXISTS invoices (
  id           TEXT PRIMARY KEY,
  tenant_id    TEXT NOT NULL REFERENCES tenants(id),
  period_start TIMESTAMPTZ NOT NULL,
  period_end   TIMESTAMPTZ NOT NULL,
  status       TEXT NOT NULL CHECK (status IN ('open','paid','void')),
  lines        JSONB NOT NULL DEFAULT '[]',
  tax_rate_bp  INTEGER NOT NULL DEFAULT 600,
  paid_at      TIMESTAMPTZ,
  payment_ref  TEXT,
  version      INTEGER NOT NULL DEFAULT 1,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS payment_intents (
  id           TEXT PRIMARY KEY,
  tenant_id    TEXT NOT NULL REFERENCES tenants(id),
  invoice_id   TEXT NOT NULL REFERENCES invoices(id),
  amount_fen   BIGINT NOT NULL CHECK (amount_fen > 0),
  status       TEXT NOT NULL CHECK (status IN ('open','confirmed','cancelled')),
  method       TEXT,
  reference    TEXT,
  created_by   TEXT,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  confirmed_at TIMESTAMPTZ
);

-- ---------- Audit (append-only) ----------
CREATE TABLE IF NOT EXISTS audit_logs (
  id          TEXT PRIMARY KEY,
  tenant_id   TEXT NOT NULL,
  actor_type  TEXT NOT NULL,
  actor_id    TEXT,
  action      TEXT NOT NULL,
  entity_type TEXT,
  entity_id   TEXT,
  metadata    JSONB NOT NULL DEFAULT '{}',
  prev_hash   TEXT NOT NULL,
  hash        TEXT NOT NULL,
  occurred_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_tenant_occurred ON audit_logs (tenant_id, occurred_at DESC);

-- ---------- Transactional outbox ----------
CREATE TABLE IF NOT EXISTS outbox (
  id           TEXT PRIMARY KEY,
  tenant_id    TEXT NOT NULL,
  name         TEXT NOT NULL,
  payload      JSONB NOT NULL,
  occurred_at  TIMESTAMPTZ NOT NULL,
  published_at TIMESTAMPTZ,
  attempts     INTEGER NOT NULL DEFAULT 0,
  last_error   TEXT,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_outbox_unpublished ON outbox (created_at) WHERE published_at IS NULL;

-- ---------- Row-level security ----------
-- Enable RLS and FORCE it on tenant tables. Policies compare tenant_id to the
-- transaction-local setting. If app.tenant_id is unset, the comparison yields
-- NULL and no rows are visible (fail closed). Table owners are subject to RLS
-- because of FORCE.
DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY[
    'memberships','api_keys','auth_sessions','jobs','candidates','applications',
    'offers','rubrics','interview_sessions','evaluations','agent_runs','usage_events',
    'invoices','payment_intents','outbox'
  ] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('DROP POLICY IF EXISTS tenant_isolation ON %I', t);
    EXECUTE format(
      'CREATE POLICY tenant_isolation ON %I USING (tenant_id = current_setting(''app.tenant_id'', true)) WITH CHECK (tenant_id = current_setting(''app.tenant_id'', true))',
      t
    );
  END LOOP;
END $$;

-- audit_logs is append-only and queried per tenant; RLS is applied as well.
ALTER TABLE audit_logs ENABLE ROW LEVEL SECURITY;
ALTER TABLE audit_logs FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenant_isolation ON audit_logs;
CREATE POLICY tenant_isolation ON audit_logs
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

-- users is global identity (not tenant-scoped). Access is controlled by
-- membership + application authorization; it must not be exposed across tenants
-- by a query path that lacks a membership check.
ALTER TABLE tenants ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenants FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenant_self ON tenants;
CREATE POLICY tenant_self ON tenants
  USING (id = current_setting('app.tenant_id', true))
  WITH CHECK (id = current_setting('app.tenant_id', true));

-- ---------- Application role ----------
-- The role must already exist (created by infrastructure). Grant DML only.
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ios_app') THEN
    GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO ios_app;
    GRANT USAGE ON SCHEMA public TO ios_app;
    -- audit_logs is append-only: the application may read and append, never
    -- update or delete. This REVOKE must run after the blanket GRANT above.
    REVOKE UPDATE, DELETE ON audit_logs FROM ios_app;
  END IF;
END $$;

COMMIT;
