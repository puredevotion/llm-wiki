-- Connected accounts (Gmail, calendar, Home Assistant, messengers). config_json holds
-- non-secret settings; secrets_enc is the AES-GCM sealed JSON of the secret fields.
CREATE TABLE IF NOT EXISTS connectors (
  kind TEXT PRIMARY KEY,
  config_json TEXT NOT NULL DEFAULT '{}',
  secrets_enc BLOB,
  status TEXT NOT NULL DEFAULT 'configured',
  last_checked_at TEXT,
  last_error TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL
);
