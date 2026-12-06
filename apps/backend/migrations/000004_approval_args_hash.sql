-- Phase 1 fixes: approvals record the sha256 of their canonical args, which
-- is verified before an approved call runs. Runs once (schema_migrations).

ALTER TABLE approvals ADD COLUMN args_hash TEXT NOT NULL DEFAULT '';
