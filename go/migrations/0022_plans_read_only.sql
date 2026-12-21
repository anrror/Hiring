-- Re-assert the read-only plan catalog and the append-only audit log.
--
-- Migration 0001 granted SELECT/INSERT/UPDATE/DELETE on ALL TABLES to ios_app.
-- Tables created later (plans in 0021) therefore inherit write privileges
-- whenever 0001 is replayed (for example by the RLS conformance test, which
-- applies 0001 directly). The commercial catalog is owned by migrations: the
-- application must not change prices, seat limits or AI-hour allowances. The
-- audit log is append-only by design. Restating both invariants here keeps them
-- true after any schema-wide grant.

BEGIN;

REVOKE INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER ON plans FROM ios_app;
REVOKE UPDATE, DELETE ON audit_logs FROM ios_app;

-- Restore canonical catalog names if a write had succeeded.
UPDATE plans SET name = 'AI Hiring OS · Team' WHERE id = 'plan-ai-team' AND name <> 'AI Hiring OS · Team';
UPDATE plans SET name = 'AI Hiring OS · Business' WHERE id = 'plan-ai-business' AND name <> 'AI Hiring OS · Business';
UPDATE plans SET name = 'AI Hiring OS · Enterprise' WHERE id = 'plan-ai-enterprise' AND name <> 'AI Hiring OS · Enterprise';
UPDATE plans SET name = 'Recruiting Suite · Starter' WHERE id = 'plan-suite-starter' AND name <> 'Recruiting Suite · Starter';
UPDATE plans SET name = 'Recruiting Suite · Team' WHERE id = 'plan-suite-team' AND name <> 'Recruiting Suite · Team';
UPDATE plans SET name = 'Recruiting Suite · Business' WHERE id = 'plan-suite-business' AND name <> 'Recruiting Suite · Business';
UPDATE plans SET name = 'Recruiting Suite · Enterprise' WHERE id = 'plan-suite-enterprise' AND name <> 'Recruiting Suite · Enterprise';

COMMIT;
