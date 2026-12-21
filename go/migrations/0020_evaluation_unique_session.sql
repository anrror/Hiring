-- Exactly one scorecard per interview session.
--
-- The Node product already refuses a second evaluation for a session
-- ("该会话已有评分卡；请人工复核，或先删除后再重新评估"). The Go Evidence
-- context only wrote rows and never checked, so the same session could grow
-- several conflicting scorecards (and an AI draft could be regenerated over a
-- submitted one). The application now refuses with 409 EVALUATION_EXISTS; this
-- unique index makes the invariant durable under concurrent requests and direct
-- SQL.
--
-- Consent withdrawal deletes scorecards, so a new draft after withdrawal (new
-- consent) is still possible: the index constrains live rows only.
-- Existing databases are expected to have no duplicates; if one is found the
-- migration fails loudly rather than silently deleting human data.

BEGIN;

CREATE UNIQUE INDEX IF NOT EXISTS uq_evaluations_tenant_session
  ON evaluations (tenant_id, session_id);

COMMIT;
