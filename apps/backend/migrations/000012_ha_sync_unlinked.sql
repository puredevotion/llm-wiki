-- Home Assistant items whose kbase item stopped syncing with them (unflagged, or moved to another
-- list or calendar). They are left alone in Home Assistant and never imported into kbase again;
-- flagging the same kbase item for that entity links it back. Additive only.
CREATE TABLE IF NOT EXISTS ha_sync_unlinked (
  kind TEXT NOT NULL CHECK (kind IN ('task', 'event')),
  ha_entity TEXT NOT NULL,
  ha_uid TEXT NOT NULL,
  kb_id TEXT NOT NULL,
  unlinked_at TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (kind, ha_entity, ha_uid)
);
