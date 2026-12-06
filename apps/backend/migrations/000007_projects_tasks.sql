-- Phase 1.5: first-class projects and tasks (GTD statuses). Additive only.
-- Runs once (schema_migrations). Number 000006 belongs to the events stream.
-- Timestamps are fixed-width UTC text (see tsLayout) so they compare as text.
-- Optional references are NULL when unset, never an empty string, so the
-- foreign keys hold.

CREATE TABLE IF NOT EXISTS projects (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'paused', 'done')),
  description TEXT NOT NULL DEFAULT '',
  metadata_json TEXT NOT NULL DEFAULT '{}',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS tasks (
  id TEXT PRIMARY KEY,
  title TEXT NOT NULL,
  notes TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'inbox' CHECK (status IN ('inbox', 'next', 'waiting', 'someday', 'done')),
  project_id TEXT REFERENCES projects(id),
  assignee_actor_id TEXT REFERENCES actors(id),
  waiting_on_actor_id TEXT REFERENCES actors(id),
  context TEXT NOT NULL DEFAULT '',
  due_at TEXT,
  scheduled_at TEXT,
  completed_at TEXT,
  position REAL NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_projects_status ON projects(status, created_at);
CREATE INDEX IF NOT EXISTS idx_tasks_status_position ON tasks(status, position);
CREATE INDEX IF NOT EXISTS idx_tasks_project ON tasks(project_id);
CREATE INDEX IF NOT EXISTS idx_tasks_assignee ON tasks(assignee_actor_id);
CREATE INDEX IF NOT EXISTS idx_tasks_due ON tasks(due_at);
