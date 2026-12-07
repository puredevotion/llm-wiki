-- Two-way sync with Home Assistant. Additive only.
-- tasks.ha_list: optional HA todo entity id (for example todo.house_tasks); only flagged tasks sync.
ALTER TABLE tasks ADD COLUMN ha_list TEXT NOT NULL DEFAULT '';

-- One row per synced item: the mapping between a kbase item and its Home Assistant counterpart plus
-- the snapshot used to detect changes (HA todo items carry no modified time).
-- kind is 'task' (kb_id = tasks.id, ha_entity = todo entity) or 'event' (kb_id = events.id,
-- ha_entity = calendar entity). state is 'synced', 'kb_deleted' (removed in kbase, kept in HA) or
-- 'ha_deleted' (removed in HA, kept in kbase); the last two are surfaced, never propagated.
CREATE TABLE IF NOT EXISTS ha_sync_items (
  kind TEXT NOT NULL CHECK (kind IN ('task', 'event')),
  kb_id TEXT NOT NULL,
  ha_entity TEXT NOT NULL,
  ha_uid TEXT NOT NULL,
  kb_hash TEXT NOT NULL DEFAULT '',
  ha_hash TEXT NOT NULL DEFAULT '',
  kb_updated_at TEXT NOT NULL DEFAULT '',
  ha_observed_at TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'synced' CHECK (state IN ('synced', 'kb_deleted', 'ha_deleted')),
  note TEXT NOT NULL DEFAULT '',
  last_synced_at TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (kind, kb_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_ha_sync_ha ON ha_sync_items(kind, ha_entity, ha_uid);
