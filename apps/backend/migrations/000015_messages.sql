-- WhatsApp and Signal messages, kept for analysis and replies (the newest KBASE_MESSAGES_MAX).
-- The text is untrusted third-party content. Attachments are not stored, only that one existed.
-- (channel, external_id) makes a message unique, so storing the same message twice is harmless.
CREATE TABLE IF NOT EXISTS messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  channel TEXT NOT NULL CHECK (channel IN ('whatsapp', 'signal')),
  external_id TEXT NOT NULL,
  chat_id TEXT NOT NULL,
  chat_name TEXT NOT NULL DEFAULT '',
  sender TEXT NOT NULL DEFAULT '',
  sender_actor_id TEXT NOT NULL DEFAULT '',
  direction TEXT NOT NULL CHECK (direction IN ('in', 'out')),
  sent_at TEXT NOT NULL,
  received_at TEXT NOT NULL,
  body TEXT NOT NULL DEFAULT '',
  reply_to TEXT NOT NULL DEFAULT '',
  has_attachment INTEGER NOT NULL DEFAULT 0,
  attachment_type TEXT NOT NULL DEFAULT '',
  UNIQUE (channel, external_id)
);

CREATE INDEX IF NOT EXISTS idx_messages_sent ON messages(sent_at, id);
CREATE INDEX IF NOT EXISTS idx_messages_received ON messages(received_at, id);
CREATE INDEX IF NOT EXISTS idx_messages_chat ON messages(chat_id, sent_at);
CREATE INDEX IF NOT EXISTS idx_messages_sender ON messages(sender, sent_at);
CREATE INDEX IF NOT EXISTS idx_messages_actor ON messages(sender_actor_id, sent_at);

-- Full-text index over the message text (stemmed like the zettel index). External content: the
-- triggers keep it in step, so deletes (pruning, purging a person) leave nothing searchable.
CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts USING fts5(
  body,
  content='messages',
  content_rowid='id',
  tokenize='porter unicode61 remove_diacritics 2'
);

CREATE TRIGGER IF NOT EXISTS messages_ai AFTER INSERT ON messages BEGIN
  INSERT INTO messages_fts(rowid, body) VALUES (new.id, new.body);
END;
CREATE TRIGGER IF NOT EXISTS messages_ad AFTER DELETE ON messages BEGIN
  INSERT INTO messages_fts(messages_fts, rowid, body) VALUES('delete', old.id, old.body);
END;
CREATE TRIGGER IF NOT EXISTS messages_au AFTER UPDATE ON messages BEGIN
  INSERT INTO messages_fts(messages_fts, rowid, body) VALUES('delete', old.id, old.body);
  INSERT INTO messages_fts(rowid, body) VALUES (new.id, new.body);
END;
