-- event -> actor (a person an event involves), so a person's timeline lists their events.
CREATE TABLE IF NOT EXISTS event_actors (
  event_id TEXT NOT NULL REFERENCES events(id),
  actor_id TEXT NOT NULL REFERENCES actors(id),
  occurred_at TEXT NOT NULL,
  PRIMARY KEY (event_id, actor_id)
);

CREATE INDEX IF NOT EXISTS idx_event_actors_actor ON event_actors(actor_id, occurred_at);
