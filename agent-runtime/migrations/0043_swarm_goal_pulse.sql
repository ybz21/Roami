CREATE TABLE swarm_goal_pulse (
 id TEXT PRIMARY KEY,
 swarm_id TEXT NOT NULL REFERENCES swarm_groups(id),
 delegation_id TEXT NOT NULL REFERENCES swarm_goal_delegations(id),
 state TEXT NOT NULL CHECK(state IN ('healthy','degraded','stalled','waiting_approval','paused')),
 pulse_interval_ms INTEGER NOT NULL DEFAULT 900000 CHECK(pulse_interval_ms>0),
 config_epoch INTEGER NOT NULL DEFAULT 0 CHECK(config_epoch>=0),
 last_consumed_window INTEGER NOT NULL,
 next_due_ms INTEGER,
 last_pulse_ms INTEGER,
 stall_reason TEXT,
 stall_since_ms INTEGER,
 breaker_attempts INTEGER NOT NULL DEFAULT 0 CHECK(breaker_attempts>=0),
 breaker_opened_ms INTEGER,
 heal_actions_json TEXT,
 updated_ms INTEGER NOT NULL
);
CREATE UNIQUE INDEX swarm_goal_pulse_scope ON swarm_goal_pulse(swarm_id,delegation_id);
CREATE INDEX swarm_goal_pulse_due ON swarm_goal_pulse(next_due_ms,id) WHERE next_due_ms IS NOT NULL;

CREATE TABLE swarm_pulse_events (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 goal_id TEXT NOT NULL REFERENCES swarm_goal_pulse(id),
 pulse_ms INTEGER NOT NULL,
 outcome TEXT NOT NULL,
 detail_json TEXT NOT NULL CHECK(json_valid(detail_json) AND json_type(detail_json)='object')
);
CREATE INDEX swarm_pulse_events_goal ON swarm_pulse_events(goal_id,pulse_ms);

CREATE TABLE swarm_pulse_admissions (
 pulse_id TEXT PRIMARY KEY NOT NULL,
 goal_id TEXT NOT NULL REFERENCES swarm_goal_pulse(id),
 config_epoch INTEGER NOT NULL,
 occurrence_window INTEGER NOT NULL,
 batch_id TEXT NOT NULL UNIQUE REFERENCES swarm_coordination_batches(id),
 turn_id TEXT NOT NULL UNIQUE REFERENCES turns(id),
 state TEXT NOT NULL CHECK(state IN ('admitted','settled')),
 created_ms INTEGER NOT NULL,
 UNIQUE(goal_id,config_epoch,occurrence_window)
);
CREATE INDEX swarm_pulse_admissions_unsettled ON swarm_pulse_admissions(goal_id) WHERE state='admitted';
CREATE TRIGGER swarm_pulse_admission_identity BEFORE UPDATE OF pulse_id,goal_id,config_epoch,occurrence_window,batch_id,turn_id,created_ms
 ON swarm_pulse_admissions BEGIN
 SELECT RAISE(ABORT,'SWARM_PULSE_ADMISSION_IMMUTABLE');
END;
CREATE INDEX swarm_goal_pulse_pending_job ON jobs(aggregate_id)
 WHERE kind='swarm.goal.pulse' AND state IN ('queued','running');

INSERT INTO swarm_goal_pulse(id,swarm_id,delegation_id,state,last_consumed_window,next_due_ms,updated_ms)
SELECT d.id,g.id,d.id,'healthy',stamp/900000,(stamp/900000+1)*900000,stamp
FROM swarm_goal_delegations d JOIN swarm_groups g ON g.id=d.swarm_id
JOIN conversations c ON c.id=g.conversation_id
CROSS JOIN (SELECT CAST(strftime('%s','now') AS INTEGER)*1000 AS stamp)
WHERE d.revoked_ms IS NULL AND g.archived=0 AND c.deleted_ms IS NULL;
