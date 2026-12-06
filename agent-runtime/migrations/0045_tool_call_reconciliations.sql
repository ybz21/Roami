ALTER TABLE tool_calls ADD COLUMN native_launch_key TEXT;
ALTER TABLE tool_calls ADD COLUMN action_revision INTEGER CHECK(action_revision > 0);
ALTER TABLE tool_calls ADD COLUMN action_sha256 TEXT CHECK(length(action_sha256)=64);

CREATE TABLE tool_call_reconciliations (
  id TEXT PRIMARY KEY,
  tool_call_id TEXT NOT NULL,
  turn_id TEXT NOT NULL,
  lease_epoch INTEGER NOT NULL,
  owner_id TEXT NOT NULL,
  native_launch_key TEXT,
  prompt_id TEXT NOT NULL,
  intent_id TEXT NOT NULL,
  task_revision INTEGER NOT NULL CHECK(task_revision > 0),
  manifest_sha256 TEXT CHECK(length(manifest_sha256)=64),
  outcome TEXT NOT NULL CHECK(outcome IN ('needs_human','confirmed_not_submitted','confirmed_done')),
  evidence_key TEXT NOT NULL,
  decided_ms INTEGER NOT NULL,
  result_message_id TEXT,
  disposition TEXT CHECK(disposition IN ('retry','abandon')),
  disposed_by TEXT,
  disposition_reason TEXT,
  disposed_ms INTEGER,
  UNIQUE(tool_call_id,lease_epoch),
  CHECK (
    (disposition IS NULL AND disposed_by IS NULL AND disposition_reason IS NULL AND disposed_ms IS NULL)
    OR (disposition IS NOT NULL AND disposed_by IS NOT NULL AND disposition_reason IS NOT NULL
        AND disposed_ms IS NOT NULL)
  )
);

CREATE INDEX tool_call_reconciliations_pending
  ON tool_call_reconciliations(turn_id,owner_id,decided_ms) WHERE outcome='needs_human';
CREATE INDEX tool_call_reconciliations_intent
  ON tool_call_reconciliations(owner_id,intent_id,task_revision,manifest_sha256);
CREATE INDEX tool_call_reconciliations_retention
  ON tool_call_reconciliations(decided_ms) WHERE outcome!='needs_human';
CREATE INDEX tool_calls_unsettled_writes ON tool_calls(turn_id,lease_epoch)
  WHERE effect='write' AND state IN ('planned','running','unknown');

ALTER TABLE runtime_history RENAME TO runtime_history_v42;
CREATE TABLE runtime_history (
  source TEXT NOT NULL CHECK(source IN ('events','jobs','swarm_posts','tool_call_reconciliations')),
  source_id TEXT NOT NULL,
  archived_ms INTEGER NOT NULL,
  record_json TEXT NOT NULL CHECK(json_valid(record_json)),
  PRIMARY KEY(source,source_id)
) WITHOUT ROWID;
INSERT INTO runtime_history SELECT source,source_id,archived_ms,record_json FROM runtime_history_v42;
DROP TABLE runtime_history_v42;
