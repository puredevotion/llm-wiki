-- Phase 1 fixes: separate human principals (who decide approvals and manage
-- agents) from machine agents, and record who created each agent. Runs once
-- (schema_migrations).

ALTER TABLE agents ADD COLUMN kind TEXT NOT NULL DEFAULT 'machine' CHECK (kind IN ('machine', 'human'));
ALTER TABLE agents ADD COLUMN created_by TEXT NOT NULL DEFAULT '';
