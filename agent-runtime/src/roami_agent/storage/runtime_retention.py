"""Archive settled, unreferenced history while preserving the active ledgers."""

import json

from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row
from roami_agent.storage.external_action_reconciliation import RETENTION_CANDIDATES

RETENTION_MS = 30 * 24 * 60 * 60 * 1000
BATCH_SIZE = 128

CANDIDATES = {
    "tool_call_reconciliations": RETENTION_CANDIDATES,
    "approval_gate_events": (
        "SELECT e.* FROM approval_gate_events e WHERE e.at_ms<? "
        "AND NOT EXISTS(SELECT 1 FROM action_intents i WHERE i.id=e.intent_id) "
        "AND NOT EXISTS(SELECT 1 FROM approval_gate_decisions d WHERE d.id=e.decision_id "
        "OR (d.intent_id=e.intent_id AND (e.base_version_id IS NULL OR d.base_version_id=e.base_version_id))) "
        "AND NOT EXISTS(SELECT 1 FROM approval_gate_claims c WHERE c.intent_id=e.intent_id AND c.claim_state!='settled') "
        "AND NOT EXISTS(SELECT 1 FROM tool_call_reconciliations r WHERE r.intent_id=e.intent_id AND r.outcome='needs_human') "
        "AND NOT EXISTS(SELECT 1 FROM deliveries n WHERE n.event_id=json_extract(e.detail_json,'$.eventId')) "
        "ORDER BY e.at_ms,e.id LIMIT ?"
    ),
    "approval_gate_decisions": (
        "SELECT d.* FROM approval_gate_decisions d WHERE d.decided_ms<? "
        "AND NOT EXISTS(SELECT 1 FROM action_intents i WHERE i.id=d.intent_id) "
        "AND NOT EXISTS(SELECT 1 FROM approval_gate_claims c WHERE c.intent_id=d.intent_id AND c.claim_state!='settled') "
        "AND NOT EXISTS(SELECT 1 FROM tool_call_reconciliations r WHERE r.intent_id=d.intent_id AND r.outcome='needs_human') "
        "AND NOT EXISTS(SELECT 1 FROM swarm_commands c, "
        "json_tree(CASE WHEN json_valid(c.receipt_json) THEN c.receipt_json ELSE '{}' END) j "
        "WHERE c.command_key=d.idempotency_key OR (j.type='text' AND j.value IN (d.id,d.idempotency_key))) "
        "ORDER BY d.decided_ms,d.id LIMIT ?"
    ),
    "approval_gate_claims": (
        "SELECT c.rowid AS id,c.* FROM approval_gate_claims c WHERE c.updated_ms<? AND c.claim_state='settled' "
        "AND NOT EXISTS(SELECT 1 FROM action_intents i WHERE i.id=c.intent_id) "
        "AND NOT EXISTS(SELECT 1 FROM approval_gate_decisions d WHERE d.intent_id=c.intent_id) "
        "AND NOT EXISTS(SELECT 1 FROM tool_call_reconciliations r WHERE r.intent_id=c.intent_id "
        "AND r.outcome='needs_human') ORDER BY c.updated_ms,c.rowid LIMIT ?"
    ),
    "context_rollover_checkpoints": (
        "SELECT k.* FROM context_rollover_checkpoints k JOIN swarm_members m ON m.id=k.member_id "
        "JOIN swarm_groups g ON g.id=m.swarm_id JOIN branches b ON b.id=k.branch_id "
        "JOIN conversations c ON c.id=b.conversation_id JOIN owner_versions v ON v.owner_id=g.owner_id "
        "WHERE k.updated_ms<? AND NOT (g.archived=0 AND m.retired_ms IS NULL "
        "AND c.deleted_ms IS NULL AND c.active_branch_id=b.id AND b.epoch=k.source_epoch "
        "AND v.memory_epoch=k.memory_epoch AND ((k.invalidated_ms IS NULL "
        "AND (m.execution_generation=coalesce(k.next_generation,k.generation) OR EXISTS "
        "(SELECT 1 FROM swarm_member_provider_generations original JOIN swarm_member_provider_generations current "
        "ON current.member_id=original.member_id AND current.provider_id=original.provider_id "
        "WHERE original.member_id=m.id AND original.rollover_checkpoint_id=k.id "
        "AND current.generation=m.execution_generation))) OR EXISTS "
        "(SELECT 1 FROM context_snapshots s WHERE s.id=k.snapshot_id AND s.state='ready' "
        "AND NOT EXISTS (SELECT 1 FROM context_snapshots n WHERE n.branch_id=s.branch_id "
        "AND n.branch_epoch=s.branch_epoch AND n.memory_epoch=s.memory_epoch AND n.state='ready' "
        "AND (n.created_ms,n.rowid)>(s.created_ms,s.rowid))))) "
        "AND NOT EXISTS(SELECT 1 FROM prompt_manifests p JOIN turns t ON t.id=p.turn_id "
        "WHERE p.snapshot_id=k.snapshot_id AND t.state IN ('queued','running')) "
        "AND NOT EXISTS(SELECT 1 FROM action_versions a, json_tree(a.manifest_json) j "
        "WHERE j.type='text' AND j.value=k.id) "
        "AND NOT EXISTS(SELECT 1 FROM swarm_commands d, "
        "json_tree(CASE WHEN json_valid(d.receipt_json) THEN d.receipt_json ELSE '{}' END) j "
        "WHERE j.type='text' AND j.value=k.id) ORDER BY k.updated_ms,k.id LIMIT ?"
    ),
    "swarm_pulse_events": (
        "SELECT p.* FROM swarm_pulse_events p WHERE p.pulse_ms<? AND NOT EXISTS "
        "(SELECT 1 FROM swarm_pulse_admissions a WHERE a.pulse_id=json_extract(p.detail_json,'$.pulseId') "
        "AND a.state='admitted') AND NOT EXISTS "
        "(SELECT 1 FROM jobs j WHERE j.id=json_extract(p.detail_json,'$.pulseId') "
        "AND j.state IN ('queued','running')) ORDER BY p.pulse_ms,p.id LIMIT ?"
    ),
    "events": (
        "SELECT e.* FROM events e LEFT JOIN turns t ON t.id=e.turn_id "
        "WHERE e.kind IN ('message.delta','swarm.changed','swarm.inbox.read') AND e.created_ms<? "
        "AND (e.kind!='message.delta' OR t.state IN ('completed','failed','interrupted')) "
        "AND NOT EXISTS(SELECT 1 FROM tasks WHERE id=e.task_id "
        "AND state NOT IN ('succeeded','failed','cancelled')) "
        "AND e.id < (SELECT MAX(last.id) FROM events last WHERE last.conversation_id=e.conversation_id) "
        "AND NOT EXISTS(SELECT 1 FROM deliveries WHERE event_id=e.id) "
        "AND NOT EXISTS(SELECT 1 FROM reminder_firings WHERE event_id=e.id) "
        "AND NOT EXISTS(SELECT 1 FROM notification_send_windows WHERE event_id=e.id) "
        "AND NOT EXISTS(SELECT 1 FROM memory_sources WHERE event_id=e.id) "
        "AND NOT EXISTS(SELECT 1 FROM swarm_coordination_results WHERE receipt_id=e.id) "
        "AND NOT EXISTS(SELECT 1 FROM swarm_result_observations WHERE receipt_id=e.id) "
        "AND NOT EXISTS(SELECT 1 FROM action_intents i WHERE i.created_turn_id=e.turn_id) "
        "AND NOT EXISTS(SELECT 1 FROM action_versions v WHERE v.created_turn_id=e.turn_id) "
        "AND NOT EXISTS(SELECT 1 FROM action_reviews r WHERE r.turn_id=e.turn_id) "
        "AND NOT EXISTS(SELECT 1 FROM swarm_commands c, "
        "json_tree(CASE WHEN json_valid(c.receipt_json) THEN c.receipt_json ELSE '{}' END) j "
        "WHERE j.type='integer' AND j.key IN ('eventId','receiptId','evidenceEventId') AND j.value=e.id) "
        "AND NOT EXISTS(SELECT 1 FROM tool_call_reconciliations r "
        "WHERE r.turn_id=e.turn_id AND r.outcome='needs_human') "
        "ORDER BY e.id LIMIT ?"
    ),
    "jobs": (
        "SELECT j.* FROM jobs j WHERE j.state='done' AND j.lease_owner IS NULL AND j.lease_until_ms IS NULL "
        "AND j.available_ms<? AND (j.kind='swarm.advance' OR (j.kind='swarm.goal.pulse' "
        "AND json_type(j.payload_json,'$.outcome')='text' AND NOT EXISTS "
        "(SELECT 1 FROM swarm_pulse_admissions a WHERE a.pulse_id=j.id AND a.state='admitted'))) "
        "AND NOT EXISTS (SELECT 1 FROM swarm_commands c, "
        "json_tree(CASE WHEN json_valid(c.receipt_json) THEN c.receipt_json ELSE '{}' END) r "
        "WHERE c.command_key=j.dedupe_key OR (r.type='text' AND r.value IN (j.id,j.dedupe_key))) "
        "AND NOT EXISTS (SELECT 1 FROM action_versions v, json_tree(v.manifest_json) r "
        "WHERE r.type='text' AND r.value IN (j.id,j.dedupe_key)) "
        "ORDER BY j.available_ms,j.id LIMIT ?"
    ),
    "swarm_posts": (
        "SELECT p.* FROM swarm_posts p WHERE p.created_ms<? "
        "AND p.id < (SELECT newer.id FROM swarm_posts newer WHERE newer.swarm_id=p.swarm_id "
        "ORDER BY newer.id DESC LIMIT 1 OFFSET 99) "
        "AND (p.turn_id IS NULL OR EXISTS(SELECT 1 FROM turns WHERE id=p.turn_id "
        "AND state IN ('completed','failed','interrupted'))) "
        "AND (p.author!='human' OR p.turn_id IS NOT NULL OR p.delivery_json IS NOT NULL) "
        "AND NOT EXISTS(SELECT 1 FROM tasks WHERE id=p.task_id "
        "AND state NOT IN ('succeeded','failed','cancelled')) "
        "AND NOT EXISTS(SELECT 1 FROM swarm_post_routes WHERE post_id=p.id OR reply_to_post_id=p.id) "
        "AND NOT EXISTS(SELECT 1 FROM swarm_inbox WHERE handled_post_id=p.id) "
        "AND NOT EXISTS(SELECT 1 FROM swarm_commands WHERE json_extract(CASE WHEN json_valid(receipt_json) THEN receipt_json ELSE '{}' END,'$.id')=p.id) "
        "ORDER BY p.created_ms LIMIT ?"
    ),
}


async def collect_runtime_history(database, *, stamp=None):
    stamp = now_ms() if stamp is None else stamp
    bounds = stamp - RETENTION_MS, BATCH_SIZE

    def candidates(db):
        return [source for source, sql in CANDIDATES.items() if db.execute(sql, bounds).fetchone()]

    def archive(db, sources):
        count = 0
        for source in sources:
            records = db.execute(CANDIDATES[source], bounds).fetchall()
            if source == "approval_gate_claims":
                # Claim identity has to survive SQLite rowid reuse.
                delete = "DELETE FROM approval_gate_claims WHERE intent_id=? AND base_version_id=?"
                identifiers = [
                    (record["intent_id"], record["base_version_id"]) for record in records
                ]
                keys = [encoded(list(identifier)) for identifier in identifiers]
            else:
                delete = f"DELETE FROM {source} WHERE id=?"
                identifiers = [(record["id"],) for record in records]
                keys = [str(record["id"]) for record in records]
            db.executemany(
                "INSERT INTO runtime_history(source,source_id,archived_ms,record_json) VALUES(?,?,?,?)",
                [
                    (source, key, stamp, encoded(dict(record)))
                    for key, record in zip(keys, records, strict=True)
                ],
            )
            db.executemany(delete, identifiers)
            count += len(records)
        return count

    sources = await database.call(candidates)
    return await database.call(lambda db: archive(db, sources), write=True) if sources else 0


def archived_record(db, source, source_id):
    saved = row(
        db,
        "SELECT record_json FROM runtime_history WHERE source=? AND source_id=?",
        (source, str(source_id)),
    )
    return json.loads(saved["record_json"]) if saved else None


def reconciliation_evidence(db, owner, tool_call_id, lease_epoch):
    """Evidence lookup for an already-issued action; missing evidence requires reconciliation."""
    saved = row(
        db,
        "SELECT * FROM tool_call_reconciliations WHERE owner_id=? AND tool_call_id=? AND lease_epoch=?",
        (owner, tool_call_id, lease_epoch),
    )
    if not saved:
        cold = row(
            db,
            "SELECT record_json FROM runtime_history WHERE source='tool_call_reconciliations' "
            "AND json_extract(record_json,'$.owner_id')=? AND json_extract(record_json,'$.tool_call_id')=? "
            "AND json_extract(record_json,'$.lease_epoch')=?",
            (owner, tool_call_id, lease_epoch),
        )
        saved = json.loads(cold["record_json"]) if cold else None
    return saved or {"outcome": "needs_human"}


def archived_job_key(db, key):
    return (
        row(
            db,
            "SELECT 1 FROM runtime_history WHERE source='jobs' AND json_extract(record_json,'$.kind')='swarm.goal.pulse' "
            "AND json_extract(record_json,'$.dedupe_key')=?",
            (key,),
        )
        is not None
    )
