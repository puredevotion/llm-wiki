-- Tasks gain the in_progress status (started work). SQLite cannot alter a CHECK constraint, so the
-- table is rebuilt with the same columns, data and indexes. No other table references tasks.
CREATE TABLE tasks_new (
  id TEXT PRIMARY KEY,
  title TEXT NOT NULL,
  notes TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'inbox' CHECK (status IN ('inbox', 'next', 'in_progress', 'waiting', 'someday', 'done')),
  project_id TEXT REFERENCES projects(id),
  assignee_actor_id TEXT REFERENCES actors(id),
  waiting_on_actor_id TEXT REFERENCES actors(id),
  context TEXT NOT NULL DEFAULT '',
  due_at TEXT,
  scheduled_at TEXT,
  completed_at TEXT,
  position REAL NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  ha_list TEXT NOT NULL DEFAULT ''
);

INSERT INTO tasks_new (id, title, notes, status, project_id, assignee_actor_id, waiting_on_actor_id, context, due_at, scheduled_at, completed_at, position, created_at, updated_at, ha_list)
SELECT id, title, notes, status, project_id, assignee_actor_id, waiting_on_actor_id, context, due_at, scheduled_at, completed_at, position, created_at, updated_at, ha_list FROM tasks;

DROP TABLE tasks;
ALTER TABLE tasks_new RENAME TO tasks;

CREATE INDEX IF NOT EXISTS idx_tasks_status_position ON tasks(status, position);
CREATE INDEX IF NOT EXISTS idx_tasks_project ON tasks(project_id);
CREATE INDEX IF NOT EXISTS idx_tasks_assignee ON tasks(assignee_actor_id);
CREATE INDEX IF NOT EXISTS idx_tasks_due ON tasks(due_at);
