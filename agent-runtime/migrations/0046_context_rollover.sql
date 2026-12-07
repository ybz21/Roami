CREATE TABLE context_rollover_checkpoints (
 id TEXT PRIMARY KEY NOT NULL,
 member_id TEXT NOT NULL REFERENCES swarm_members(id),
 generation INTEGER NOT NULL CHECK(generation>0),
 branch_id TEXT NOT NULL REFERENCES branches(id),
 source_epoch INTEGER NOT NULL,
 memory_epoch INTEGER NOT NULL,
 source_sha256 TEXT NOT NULL CHECK(length(source_sha256)=64),
 source_range TEXT NOT NULL CHECK(json_valid(source_range)),
 evidence_level TEXT NOT NULL CHECK(evidence_level IN ('runtime_transcript','provider_transcript_tail','summary_only')),
 provider_source_json TEXT CHECK(provider_source_json IS NULL OR json_valid(provider_source_json)),
 summary_digest TEXT CHECK(summary_digest IS NULL OR length(summary_digest)=64),
 snapshot_id TEXT REFERENCES context_snapshots(id) ON DELETE SET NULL,
 next_generation INTEGER CHECK(next_generation=generation+1),
 failures INTEGER NOT NULL DEFAULT 0 CHECK(failures>=0),
 last_failed_job_id TEXT,
 created_ms INTEGER NOT NULL,
 updated_ms INTEGER NOT NULL,
 invalidated_ms INTEGER
);
CREATE INDEX context_rollover_retention ON context_rollover_checkpoints(updated_ms,id);
CREATE UNIQUE INDEX context_rollover_current ON context_rollover_checkpoints(member_id)
 WHERE invalidated_ms IS NULL AND next_generation IS NULL;
CREATE UNIQUE INDEX context_rollover_handoff ON context_rollover_checkpoints(member_id,next_generation)
 WHERE next_generation IS NOT NULL;

ALTER TABLE runtime_history RENAME TO runtime_history_before_rollover;
CREATE TABLE runtime_history (
 source TEXT NOT NULL CHECK(source IN (
   'events','jobs','swarm_posts','context_rollover_checkpoints','swarm_pulse_events','tool_call_reconciliations'
 )),
 source_id TEXT NOT NULL,
 archived_ms INTEGER NOT NULL,
 record_json TEXT NOT NULL CHECK(json_valid(record_json)),
 PRIMARY KEY(source, source_id)
) WITHOUT ROWID;
INSERT INTO runtime_history SELECT * FROM runtime_history_before_rollover;
DROP TABLE runtime_history_before_rollover;
CREATE UNIQUE INDEX runtime_history_job_key ON runtime_history(json_extract(record_json,'$.dedupe_key'))
 WHERE source='jobs' AND json_extract(record_json,'$.kind')='swarm.goal.pulse';
CREATE INDEX swarm_pulse_events_retention ON swarm_pulse_events(pulse_ms,id);
CREATE INDEX swarm_pulse_events_occurrence ON swarm_pulse_events(json_extract(detail_json,'$.pulseId'));
CREATE INDEX runtime_history_reconciliation_key ON runtime_history(
 json_extract(record_json,'$.owner_id'),json_extract(record_json,'$.tool_call_id'),
 json_extract(record_json,'$.lease_epoch')
) WHERE source='tool_call_reconciliations';

CREATE TABLE context_rollover_handoffs (
 checkpoint_id TEXT PRIMARY KEY NOT NULL REFERENCES context_rollover_checkpoints(id) ON DELETE CASCADE,
 source_launch_key TEXT NOT NULL,
 source_turn_id TEXT NOT NULL REFERENCES turns(id),
 provider_tail_sha256 TEXT,
 summary_text TEXT NOT NULL CHECK(length(summary_text) BETWEEN 1 AND 6000)
);
CREATE INDEX context_compact_checkpoint_job ON jobs(json_extract(payload_json,'$.checkpointId'))
 WHERE kind='context.compact';

ALTER TABLE swarm_member_provider_generations ADD COLUMN rollover_checkpoint_id TEXT;
CREATE INDEX swarm_provider_rollover ON swarm_member_provider_generations(member_id,provider_id,generation)
 WHERE rollover_checkpoint_id IS NOT NULL;

CREATE INDEX context_rollover_branch_live ON context_rollover_checkpoints(branch_id) WHERE invalidated_ms IS NULL;
CREATE TRIGGER context_rollover_branch_changed AFTER UPDATE OF active_branch_id ON conversations
 WHEN OLD.active_branch_id IS NOT NEW.active_branch_id AND OLD.active_branch_id IS NOT NULL
BEGIN
 UPDATE context_snapshots SET state='invalid' WHERE id IN (
  SELECT snapshot_id FROM context_rollover_checkpoints WHERE branch_id=OLD.active_branch_id
 );
 UPDATE context_rollover_checkpoints
 SET invalidated_ms=CAST(strftime('%s','now') AS INTEGER)*1000
 WHERE branch_id=OLD.active_branch_id AND invalidated_ms IS NULL;
END;
