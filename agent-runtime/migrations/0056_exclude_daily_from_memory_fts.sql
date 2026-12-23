DROP TRIGGER IF EXISTS memory_fts_insert;
CREATE TRIGGER memory_fts_insert AFTER INSERT ON memory_records
WHEN new.state='active' AND new.day_key IS NULL BEGIN
  INSERT INTO memory_fts(record_id,tokens) VALUES(new.id,new.search_tokens);
END;

DROP TRIGGER IF EXISTS memory_fts_update;
CREATE TRIGGER memory_fts_update AFTER UPDATE ON memory_records BEGIN
  DELETE FROM memory_fts WHERE record_id=old.id;
  INSERT INTO memory_fts(record_id,tokens)
  SELECT new.id,new.search_tokens WHERE new.state='active' AND new.day_key IS NULL;
END;

DELETE FROM memory_fts
WHERE record_id IN (SELECT id FROM memory_records WHERE day_key IS NOT NULL);
