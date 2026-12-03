CREATE TABLE background_health (
  owner_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  failures INTEGER NOT NULL CHECK(failures > 0),
  PRIMARY KEY (owner_id, kind, scope_id)
);

ALTER TABLE conversation_reads ADD COLUMN system_event_cursor INTEGER NOT NULL DEFAULT 0;
