-- Superseded by 0004_auth_lookup_policies.sql.
--
-- The ownership-based approach for credential lookup functions could not be
-- applied reliably: ALTER FUNCTION ... OWNER requires the executing role to be
-- a member of the new owner and have schema privileges, and the migration role
-- does not own schema public. Rather than widen migration-role privileges, the
-- lookup is implemented in 0004 with a narrow SELECT policy keyed by a
-- transaction-local setting, which keeps RLS enforced and removes the need for
-- a SECURITY DEFINER function or a BYPASSRLS role entirely.
--
-- This file is intentionally a no-op so migration numbering stays stable.

SELECT 1;
