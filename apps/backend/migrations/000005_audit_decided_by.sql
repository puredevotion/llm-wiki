-- Phase 1 fixes: approval decisions (approve, deny, expire) are audited with
-- the deciding principal. Runs once (schema_migrations).

ALTER TABLE audit_log ADD COLUMN decided_by TEXT NOT NULL DEFAULT '';
