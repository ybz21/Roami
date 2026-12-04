DROP TRIGGER swarm_coordination_result_scope;
DROP TRIGGER swarm_coordination_result_immutable;
DROP INDEX swarm_coordination_result_batch;
ALTER TABLE swarm_coordination_results RENAME TO swarm_coordination_results_previous;
CREATE TABLE swarm_coordination_results(
 batch_id TEXT NOT NULL REFERENCES swarm_coordination_batches(id),
 delegation_id TEXT NOT NULL REFERENCES swarm_goal_delegations(id),
 receipt_id INTEGER NOT NULL REFERENCES events(id),
 payload_json TEXT NOT NULL CHECK(json_valid(payload_json) AND json_type(payload_json)='object'),
 PRIMARY KEY(batch_id,receipt_id)
);
INSERT INTO swarm_coordination_results SELECT * FROM swarm_coordination_results_previous;
DROP TABLE swarm_coordination_results_previous;
CREATE INDEX swarm_coordination_result_delivery ON swarm_coordination_results(delegation_id,receipt_id);
CREATE TRIGGER swarm_coordination_result_scope BEFORE INSERT ON swarm_coordination_results BEGIN
 SELECT CASE WHEN NOT EXISTS(
  SELECT 1 FROM swarm_coordination_batches b JOIN swarm_goal_delegations d ON d.id=b.delegation_id
  JOIN swarm_groups g ON g.id=b.swarm_id JOIN events e ON e.id=NEW.receipt_id
  JOIN tasks t ON t.id=e.task_id JOIN task_attempts a ON a.id=json_extract(e.payload_json,'$.runId')
  WHERE b.id=NEW.batch_id AND d.id=NEW.delegation_id
  AND e.kind='task.execution_result_recorded' AND e.conversation_id=g.conversation_id
  AND t.owner_id=g.owner_id AND t.origin_conversation_id=g.conversation_id
  AND a.task_id=t.id AND json_extract(NEW.payload_json,'$.executionReceipt.receiptId')=e.id
  AND (
   EXISTS(SELECT 1 FROM swarm_coordination_results old
          WHERE old.delegation_id=d.id AND old.receipt_id=e.id AND old.payload_json=NEW.payload_json)
   OR (a.task_revision=t.revision AND json_extract(NEW.payload_json,'$.originMessageId')=t.origin_message_id
       AND EXISTS(SELECT 1 FROM swarm_work_items w JOIN swarm_members m ON m.current_work_id=w.id
                  WHERE w.task_id=t.id AND m.swarm_id=g.id
                  AND m.id=json_extract(NEW.payload_json,'$.memberId')
                  AND m.id IN (SELECT value FROM json_each(d.member_ids_json))))
  )
 ) THEN RAISE(ABORT,'SWARM_COORDINATION_SCOPE_CONFLICT') END;
END;
CREATE TRIGGER swarm_coordination_result_immutable BEFORE UPDATE ON swarm_coordination_results BEGIN
 SELECT RAISE(ABORT,'SWARM_COORDINATION_IMMUTABLE');
END;
DROP TRIGGER swarm_result_observation_scope;
CREATE TRIGGER swarm_result_observation_scope BEFORE INSERT ON swarm_result_observations BEGIN
 SELECT CASE WHEN NOT EXISTS(
  SELECT 1 FROM prompt_manifests p JOIN turns t ON t.id=p.turn_id
  JOIN swarm_coordination_batches b ON b.turn_id=t.id
  JOIN swarm_goal_delegations d ON d.id=b.delegation_id
  JOIN swarm_groups g ON g.id=d.swarm_id JOIN events e ON e.id=NEW.receipt_id
  JOIN tasks task ON task.id=e.task_id
  WHERE p.id=NEW.manifest_id AND d.id=NEW.delegation_id
  AND t.conversation_id=g.conversation_id AND e.conversation_id=g.conversation_id
  AND e.kind='task.execution_result_recorded'
  AND task.owner_id=g.owner_id AND task.origin_conversation_id=g.conversation_id
  AND (EXISTS(SELECT 1 FROM swarm_coordination_results r WHERE r.batch_id=b.id AND r.receipt_id=e.id)
       OR EXISTS(SELECT 1 FROM swarm_work_items w JOIN swarm_members m ON m.current_work_id=w.id
                 WHERE w.task_id=task.id AND m.swarm_id=g.id
                 AND m.id IN (SELECT value FROM json_each(d.member_ids_json))))
 ) THEN RAISE(ABORT,'SWARM_COORDINATION_SCOPE_CONFLICT') END;
END;

ALTER TABLE swarm_work_items ADD COLUMN dispatch_error_since_ms INTEGER;
UPDATE swarm_work_items SET dispatch_error_since_ms=(SELECT updated_ms FROM swarm_groups WHERE id=swarm_id)
 WHERE dispatch_error IS NOT NULL;
CREATE TRIGGER swarm_work_dispatch_error_changed AFTER UPDATE OF dispatch_error ON swarm_work_items
WHEN OLD.dispatch_error IS NOT NEW.dispatch_error BEGIN
 UPDATE swarm_work_items SET dispatch_error_since_ms=CASE WHEN NEW.dispatch_error IS NOT NULL
  THEN CAST(strftime('%s','now') AS INTEGER)*1000 END WHERE id=NEW.id;
END;
