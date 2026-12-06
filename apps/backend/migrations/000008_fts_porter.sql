-- Rebuild the zettel full-text index with stemming and diacritic folding so
-- "deploying" finds "deployed" and "cafe" finds "café". The index is an
-- external-content table, so dropping it loses no data: it is repopulated from
-- zettels below. Triggers are recreated unchanged.
DROP TRIGGER IF EXISTS zettels_ai;
DROP TRIGGER IF EXISTS zettels_ad;
DROP TRIGGER IF EXISTS zettels_au;
DROP TABLE IF EXISTS zettels_fts;

CREATE VIRTUAL TABLE zettels_fts USING fts5(
  title,
  body,
  content='zettels',
  content_rowid='rowid',
  tokenize='porter unicode61 remove_diacritics 2'
);

INSERT INTO zettels_fts(zettels_fts) VALUES('rebuild');

CREATE TRIGGER zettels_ai AFTER INSERT ON zettels BEGIN
  INSERT INTO zettels_fts(rowid, title, body) VALUES (new.rowid, new.title, new.body);
END;
CREATE TRIGGER zettels_ad AFTER DELETE ON zettels BEGIN
  INSERT INTO zettels_fts(zettels_fts, rowid, title, body) VALUES('delete', old.rowid, old.title, old.body);
END;
CREATE TRIGGER zettels_au AFTER UPDATE ON zettels BEGIN
  INSERT INTO zettels_fts(zettels_fts, rowid, title, body) VALUES('delete', old.rowid, old.title, old.body);
  INSERT INTO zettels_fts(rowid, title, body) VALUES (new.rowid, new.title, new.body);
END;
