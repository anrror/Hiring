-- Versioned interview transcripts.
--
-- The Go Evidence context verifies AI quotes against a transcript, but the
-- transcript used to be supplied in the request body: any caller could invent
-- the "transcript" a quote must appear in, so the verbatim check proved nothing
-- beyond self-consistency. Transcripts are now stored per session, versioned,
-- and read by the Evidence gate before a quote is accepted.
--
-- Segments are stored as a JSONB array: they are always written and read as a
-- whole and belong to exactly one transcript, so a child table would only add
-- joins. Candidate speech is sensitive: RLS scopes rows to a tenant, and this
-- table is excluded from audit payloads and event metadata (the event carries
-- only ids and a segment count).

BEGIN;

CREATE TABLE IF NOT EXISTS transcripts (
  id         TEXT PRIMARY KEY,
  tenant_id  TEXT NOT NULL REFERENCES tenants(id),
  session_id TEXT NOT NULL REFERENCES interview_sessions(id),
  number     INTEGER NOT NULL CHECK (number >= 1),
  provider   TEXT NOT NULL,
  status     TEXT NOT NULL CHECK (status IN ('draft','final')),
  segments   JSONB NOT NULL DEFAULT '[]',
  version    INTEGER NOT NULL DEFAULT 1,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (session_id, number)
);

CREATE INDEX IF NOT EXISTS idx_transcripts_session_version ON transcripts (session_id, number DESC);
CREATE INDEX IF NOT EXISTS idx_transcripts_tenant ON transcripts (tenant_id);

ALTER TABLE transcripts ENABLE ROW LEVEL SECURITY;
ALTER TABLE transcripts FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON transcripts;
CREATE POLICY tenant_isolation ON transcripts
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'ios_app') THEN
    GRANT SELECT, INSERT, UPDATE, DELETE ON transcripts TO ios_app;
  END IF;
END $$;

COMMIT;
