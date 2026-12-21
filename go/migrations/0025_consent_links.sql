-- Candidate consent links.
--
-- Consent must be the candidate's own act, not something a recruiter records on
-- the candidate's behalf. A session therefore carries a high-entropy consent
-- link token; only its SHA-256 hash is stored. The candidate opens the link
-- (no account) and grants, refuses or withdraws consent.
--
-- The token lookup happens before any tenant session exists. Following the
-- credential-lookup design (0004), a narrow SELECT policy exposes exactly the
-- row whose token hash matches the transaction-local app.consent_token_hash,
-- and only when no tenant transaction is active. Every write still runs inside
-- the session's own tenant transaction under tenant_isolation (RLS), so a
-- public request can never read or change another tenant's rows: the lookup
-- yields only the tenant id + session id, and the subsequent read/write is
-- tenant-scoped.

BEGIN;

ALTER TABLE interview_sessions ADD COLUMN IF NOT EXISTS consent_token_hash TEXT;
ALTER TABLE interview_sessions ADD COLUMN IF NOT EXISTS consent_token_expires_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_interview_sessions_consent_token
  ON interview_sessions (consent_token_hash)
  WHERE consent_token_hash IS NOT NULL;

DROP POLICY IF EXISTS consent_link_lookup ON interview_sessions;
CREATE POLICY consent_link_lookup ON interview_sessions
  FOR SELECT
  USING (
    consent_token_hash IS NOT NULL
    AND consent_token_hash = current_setting('app.consent_token_hash', true)
    AND COALESCE(current_setting('app.tenant_id', true), '') = ''
  );

COMMIT;
