CREATE INDEX swarm_post_reply_by_source ON swarm_post_routes(swarm_id,reply_to_post_id,post_id)
 WHERE kind='reply';
CREATE INDEX swarm_coordination_queued_turn ON events(turn_id)
 WHERE kind='swarm.coordination.queued';

DROP TRIGGER swarm_coordination_result_scope;
CREATE TRIGGER swarm_coordination_result_scope BEFORE INSERT ON swarm_coordination_results BEGIN
 SELECT CASE WHEN NOT EXISTS(
  SELECT 1 FROM swarm_coordination_batches b JOIN swarm_goal_delegations d ON d.id=b.delegation_id
  JOIN swarm_groups g ON g.id=b.swarm_id JOIN events e ON e.id=NEW.receipt_id
  JOIN tasks t ON t.id=e.task_id JOIN task_attempts a ON a.id=json_extract(e.payload_json,'$.runId')
  WHERE b.id=NEW.batch_id AND d.id=NEW.delegation_id
  AND e.kind='task.execution_result_recorded' AND e.conversation_id=g.conversation_id
  AND t.owner_id=g.owner_id AND t.origin_conversation_id=g.conversation_id AND a.task_id=t.id
  AND (
   EXISTS(SELECT 1 FROM swarm_coordination_results old
          WHERE old.delegation_id=d.id AND old.receipt_id=e.id)
   OR EXISTS(
      SELECT 1 FROM events queued, json_each(queued.payload_json,'$.resultReceiptIds') ids
      WHERE queued.turn_id=b.turn_id AND queued.conversation_id=g.conversation_id
      AND queued.kind='swarm.coordination.queued'
      AND json_extract(queued.payload_json,'$.batchId')=b.id
      AND json_extract(queued.payload_json,'$.swarmId')=b.swarm_id
      AND ids.type='integer' AND ids.value=e.id
   )
   OR (a.task_revision=t.revision AND json_extract(NEW.payload_json,'$.originMessageId')=t.origin_message_id
       AND EXISTS(SELECT 1 FROM swarm_work_items w JOIN swarm_members m ON m.current_work_id=w.id
                  WHERE w.task_id=t.id AND m.swarm_id=g.id
                  AND m.id=json_extract(NEW.payload_json,'$.memberId')
                  AND m.id IN (SELECT value FROM json_each(d.member_ids_json))))
  )
 ) THEN RAISE(ABORT,'SWARM_COORDINATION_SCOPE_CONFLICT') END;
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
                 AND m.id IN (SELECT value FROM json_each(d.member_ids_json)))
       OR (json_extract(NEW.source_json,'$.kind')='task_status'
           AND EXISTS(SELECT 1 FROM swarm_member_rounds r JOIN swarm_members m ON m.id=r.member_id
                      WHERE r.task_id=task.id AND r.revision=json_extract(e.payload_json,'$.taskRevision')
                      AND m.swarm_id=g.id AND m.id IN (SELECT value FROM json_each(d.member_ids_json)))
           AND EXISTS(SELECT 1 FROM json_each(p.parts_json,'$.executionResultEvidence') proof
                      WHERE proof.type='object' AND json_extract(proof.value,'$.receiptId')=e.id
                      AND json_extract(proof.value,'$.messageId')=json_extract(NEW.source_json,'$.messageId')
                      AND json_extract(proof.value,'$.sha256')=json_extract(NEW.source_json,'$.sha256')))
  )
 ) THEN RAISE(ABORT,'SWARM_COORDINATION_SCOPE_CONFLICT') END;
END;
