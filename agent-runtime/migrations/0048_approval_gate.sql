ALTER TABLE action_intents ADD COLUMN pause_scope_json TEXT;
ALTER TABLE action_intents ADD COLUMN resume_run_id TEXT;

DROP TRIGGER action_item_immutable;
CREATE TRIGGER action_item_immutable
BEFORE UPDATE OF id,owner_id,scope_kind,scope_id,swarm_id,delegation_id,member_id,
  business_key,action_kind,created_turn_id,created_ms ON action_intents BEGIN
  SELECT RAISE(ABORT,'ACTION_INTENT_IMMUTABLE');
END;

CREATE TABLE approval_gate_decisions (
  id TEXT PRIMARY KEY NOT NULL,
  intent_id TEXT NOT NULL,
  base_version_id TEXT NOT NULL,
  decision TEXT NOT NULL CHECK(decision IN ('approved','rejected')),
  actor_owner TEXT NOT NULL,
  authority_evidence TEXT NOT NULL CHECK(length(trim(authority_evidence))>0),
  reason TEXT,
  idempotency_key TEXT NOT NULL UNIQUE,
  task_revision INTEGER CHECK(task_revision>0),
  manifest_sha256 TEXT CHECK(length(manifest_sha256)=64),
  decided_ms INTEGER NOT NULL,
  UNIQUE(intent_id,base_version_id)
);

CREATE TABLE approval_gate_claims (
  intent_id TEXT NOT NULL,
  base_version_id TEXT NOT NULL,
  claim_state TEXT NOT NULL CHECK(claim_state IN ('prepared','submitted','settled')),
  submission_evidence_key TEXT,
  run_id TEXT,
  created_ms INTEGER NOT NULL,
  updated_ms INTEGER NOT NULL,
  UNIQUE(intent_id,base_version_id)
);
CREATE UNIQUE INDEX approval_gate_submission ON approval_gate_claims(submission_evidence_key)
  WHERE submission_evidence_key IS NOT NULL;

CREATE TABLE approval_gate_events (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  intent_id TEXT NOT NULL,
  decision_id TEXT,
  receipt_id TEXT,
  base_version_id TEXT,
  actor TEXT NOT NULL CHECK(actor IN ('agent','host') OR actor GLOB 'human:?*'),
  kind TEXT NOT NULL CHECK(kind IN ('approved','rejected','paused','resumed','sla_escalated','superseded')),
  detail_json TEXT CHECK(detail_json IS NULL OR json_valid(detail_json)),
  at_ms INTEGER NOT NULL
);
CREATE INDEX approval_gate_events_binding ON approval_gate_events(intent_id,base_version_id,kind);
CREATE INDEX approval_gate_events_retention ON approval_gate_events(at_ms,id);
CREATE INDEX approval_gate_decisions_retention ON approval_gate_decisions(decided_ms,id);
CREATE INDEX approval_gate_claims_retention ON approval_gate_claims(updated_ms) WHERE claim_state='settled';
CREATE INDEX action_intents_gate_scope ON action_intents(swarm_id,delegation_id,member_id)
  WHERE pause_scope_json IS NOT NULL;

ALTER TABLE runtime_history RENAME TO runtime_history_before_approval;
CREATE TABLE runtime_history (
  source TEXT NOT NULL CHECK(source IN (
    'events','jobs','swarm_posts','context_rollover_checkpoints','swarm_pulse_events','tool_call_reconciliations',
    'approval_gate_events','approval_gate_decisions','approval_gate_claims'
  )),
  source_id TEXT NOT NULL,
  archived_ms INTEGER NOT NULL,
  record_json TEXT NOT NULL CHECK(json_valid(record_json)),
  PRIMARY KEY(source,source_id)
) WITHOUT ROWID;
INSERT INTO runtime_history SELECT * FROM runtime_history_before_approval;
DROP TABLE runtime_history_before_approval;
CREATE UNIQUE INDEX runtime_history_job_key ON runtime_history(json_extract(record_json,'$.dedupe_key'))
  WHERE source='jobs' AND json_extract(record_json,'$.kind')='swarm.goal.pulse';
CREATE INDEX runtime_history_reconciliation_key ON runtime_history(
  json_extract(record_json,'$.owner_id'),json_extract(record_json,'$.tool_call_id'),
  json_extract(record_json,'$.lease_epoch')
) WHERE source='tool_call_reconciliations';
CREATE UNIQUE INDEX runtime_history_approval_key ON runtime_history(json_extract(record_json,'$.idempotency_key'))
  WHERE source='approval_gate_decisions';
