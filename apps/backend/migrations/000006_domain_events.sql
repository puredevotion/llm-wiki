-- Event-driven activity: transactional outbox of domain events. Rows are
-- written in the same transaction as the audit or approval row they describe;
-- the projector turns unpublished rows into timeline events and graph edges.
-- Runs once (schema_migrations).

CREATE TABLE domain_events (
  id TEXT PRIMARY KEY,
  type TEXT NOT NULL,
  actor_id TEXT NOT NULL DEFAULT '',
  subject_id TEXT NOT NULL DEFAULT '',
  subject_kind TEXT NOT NULL DEFAULT '',
  occurred_at TEXT NOT NULL,
  request_id TEXT NOT NULL DEFAULT '',
  payload_json TEXT NOT NULL DEFAULT '{}',
  published_at TEXT,
  attempts INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT ''
);

CREATE INDEX idx_domain_events_pending ON domain_events (published_at, attempts, occurred_at);
CREATE INDEX idx_domain_events_actor ON domain_events (actor_id, occurred_at);
CREATE INDEX idx_domain_events_subject ON domain_events (subject_id);
CREATE INDEX idx_domain_events_request ON domain_events (request_id);
