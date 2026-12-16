"""Transactional transitions for team rounds, execution evidence and handoffs."""

import hashlib
import json

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import event, row, rows
from roami_agent.storage.swarm_private_rounds import private_round
from roami_agent.storage.task_request import task_user_request

KIND = "task.execution_result_recorded"


def result_digest(result):
    return hashlib.sha256(encoded(result).encode()).hexdigest()


def _stored(db, task_id, run_id, *, required=True):
    value = row(
        db,
        "SELECT t.origin_conversation_id,a.task_id,a.task_revision,a.id AS run_id,"
        "a.result_json,a.finished_ms FROM task_attempts a JOIN tasks t ON t.id=a.task_id "
        "WHERE a.task_id=? AND a.id=?",
        (task_id, run_id),
    )
    if not value and required:
        raise DomainError("TASK_RUN_NOT_FOUND", 404)
    if not value or value["result_json"] is None:
        return None
    result = json.loads(value["result_json"])
    digest = result_digest(result)
    payload = {
        "source": "host_execution_result",
        "taskId": value["task_id"],
        "taskRevision": value["task_revision"],
        "runId": value["run_id"],
        "resultSha256": digest,
        "executionState": result.get("state"),
        "outcomeKnown": result.get("outcomeKnown"),
        "inputStopped": result.get("inputStopped"),
    }
    return value, payload, "execution-result:" + run_id + ":" + digest


def receipt_for_run(db, task_id, run_id, *, expected_result_json=None, reconcile=False):
    stored = _stored(db, task_id, run_id)
    if stored is None or stored[1]["executionState"] is None:
        return None
    value, payload, key = stored
    if (
        expected_result_json is not None
        and result_digest(json.loads(expected_result_json)) != payload["resultSha256"]
    ):
        raise DomainError("TASK_RESULT_SUPERSEDED", 409)
    prior = row(db, "SELECT * FROM events WHERE event_key=?", (key,))
    if not reconcile:
        if _receipt_matches_task(prior, value):
            return {"receiptId": prior["id"], **payload}
        return None
    if (
        prior
        or value["finished_ms"] is not None
        and row(
            db,
            "SELECT 1 FROM jobs WHERE kind='task.verify' AND aggregate_id=? "
            "AND json_extract(payload_json,'$.runId')=? LIMIT 1",
            (task_id, run_id),
        )
    ):
        return _write_receipt(db, value, payload, key, prior)
    return None


def _receipt_matches_task(prior, value):
    return (
        prior
        and prior["kind"] == KIND
        and prior["task_id"] == value["task_id"]
        and prior["conversation_id"] == value["origin_conversation_id"]
    )


def _write_receipt(db, value, payload, key, prior):
    if payload["executionState"] is None:
        raise DomainError("TASK_RESULT_REQUIRED", 409)
    if _receipt_matches_task(prior, value):
        if json.loads(prior["payload_json"]) != payload:
            db.execute(
                "UPDATE events SET payload_json=? WHERE id=?", (encoded(payload), prior["id"])
            )
        return {"receiptId": prior["id"], **payload}
    if prior:
        # Keep the mismatched event and its historical references.
        db.execute(
            "UPDATE events SET event_key=? WHERE id=?",
            ("retired-receipt-key:" + str(prior["id"]) + ":" + key, prior["id"]),
        )
    receipt_id = event(
        db, value["origin_conversation_id"], KIND, payload, task_id=value["task_id"], key=key
    )
    return {"receiptId": receipt_id, **payload}


def record_execution_result(db, task_id, run_id):
    stored = _stored(db, task_id, run_id)
    if stored is None:
        raise DomainError("TASK_RESULT_REQUIRED", 409)
    value, payload, key = stored
    prior = row(db, "SELECT * FROM events WHERE event_key=?", (key,))
    return _write_receipt(db, value, payload, key, prior)


def receipt_by_id(db, receipt_id, task_id, conversation_id):
    prior = row(
        db,
        "SELECT * FROM events WHERE id=? AND kind=? AND task_id=? AND conversation_id=?",
        (receipt_id, KIND, task_id, conversation_id),
    )
    prefix = "execution-result:"
    if not prior or not prior["event_key"].startswith(prefix):
        return None
    run_id, _, digest = prior["event_key"][len(prefix) :].rpartition(":")
    stored = _stored(db, task_id, run_id, required=False)
    if stored and stored[2] == prior["event_key"]:
        return {"receiptId": receipt_id, **stored[1]}
    payload = json.loads(prior["payload_json"])
    attempt = (
        stored[0]
        if stored
        else row(
            db,
            "SELECT task_revision FROM task_attempts WHERE task_id=? AND id=?",
            (task_id, run_id),
        )
    )
    if (
        attempt
        and isinstance(payload, dict)
        and payload.get("taskRevision") == attempt["task_revision"]
        and payload.get("source") == "host_execution_result"
        and payload.get("taskId") == task_id
        and payload.get("runId") == run_id
        and payload.get("resultSha256") == digest
        and len(digest) == 64
    ):
        return {"receiptId": receipt_id, **payload}
    return None


def source_available(db, task, origin_message_id=None):
    source = row(
        db,
        "SELECT m.* FROM messages m WHERE m.id=? AND m.conversation_id=? "
        "AND m.deleted_ms IS NULL AND m.status!='deleted' AND NOT EXISTS("
        "SELECT 1 FROM context_omissions o WHERE o.owner_id=? AND o.message_id=m.id)",
        (
            origin_message_id or task["origin_message_id"],
            task["origin_conversation_id"],
            task["owner_id"],
        ),
    )
    return source is not None and task_user_request(db, source) is not None


def _checkpointed_failure(db, delegation, receipt):
    return receipt["executionState"] == "failed" and row(
        db,
        "SELECT 1 FROM swarm_coordination_batches b "
        "JOIN turns t ON t.id=b.turn_id AND t.state='completed' "
        "JOIN conversations c ON c.id=t.conversation_id AND c.active_branch_id=t.branch_id "
        "JOIN swarm_commands s ON s.owner_id=c.owner_id "
        "AND s.command_key='goal-blocker:'||b.id||':'||t.lease_epoch "
        "WHERE b.delegation_id=? AND b.swarm_id=? AND c.id=? AND s.scope_kind=? AND s.scope_id=? "
        "AND json_extract(s.receipt_json,'$.kind')='goal_blocker' "
        "AND json_extract(s.receipt_json,'$.batchId')=b.id "
        "AND json_extract(s.receipt_json,'$.delegationRevision')=? "
        "AND json_extract(s.receipt_json,'$.sourceSha256')=? "
        "AND json_extract(s.receipt_json,'$.failure.receiptId')=? "
        "AND json_extract(s.receipt_json,'$.failure.resultSha256')=? LIMIT 1",
        (
            delegation["id"],
            delegation["swarm_id"],
            delegation["mainConversationId"],
            *delegation["scope"],
            delegation["revision"],
            delegation["source_sha256"],
            receipt["receiptId"],
            receipt["resultSha256"],
        ),
    )


def pending(db, delegation, *, limit, reconcile=False):
    if reconcile:
        reconcile_result_deliveries(db, delegation["id"])
        reconcile_result_observations(db, delegation["id"])
    candidates = rows(
        db,
        "SELECT m.id AS member_id,t.*,a.id AS run_id,a.result_json "
        "FROM swarm_members m JOIN swarm_work_items w ON w.id=m.current_work_id "
        "JOIN tasks t ON t.id=w.task_id JOIN task_attempts a ON a.task_id=t.id "
        "AND a.task_revision=t.revision "
        "WHERE m.swarm_id=? AND t.origin_conversation_id=? "
        "AND m.id IN (SELECT value FROM json_each(?)) "
        "AND a.id=(SELECT id FROM task_attempts WHERE task_id=t.id "
        "AND task_revision=t.revision ORDER BY attempt_no DESC LIMIT 1) "
        "AND a.result_json IS NOT NULL ORDER BY t.id",
        (delegation["swarm_id"], delegation["mainConversationId"], delegation["member_ids_json"]),
    )
    result = []
    for task in candidates:
        if len(result) >= limit:
            break
        if private_round(db, task["id"], task["revision"]) or not source_available(db, task):
            continue
        receipt = receipt_for_run(db, task["id"], task["run_id"], reconcile=reconcile)
        if not receipt or row(
            db,
            "SELECT 1 FROM swarm_coordination_results WHERE delegation_id=? AND receipt_id=? "
            "UNION ALL SELECT 1 FROM swarm_result_observations WHERE delegation_id=? AND receipt_id=? LIMIT 1",
            (delegation["id"], receipt["receiptId"], delegation["id"], receipt["receiptId"]),
        ):
            continue
        if _checkpointed_failure(db, delegation, receipt):
            continue
        result.append(
            {
                "memberId": task["member_id"],
                "taskId": task["id"],
                "taskRevision": task["revision"],
                "runId": task["run_id"],
                "originMessageId": task["origin_message_id"],
                "executionReceipt": receipt,
                "result": json.loads(task["result_json"]),
            }
        )
    return result


# The latest delivery gates retries. The observation ledger is the consumption record.
UNOBSERVED_DELIVERIES = (
    " FROM swarm_coordination_results r JOIN swarm_coordination_batches b ON b.id=r.batch_id "
    "JOIN turns t ON t.id=b.turn_id "
    "WHERE NOT EXISTS(SELECT 1 FROM swarm_result_observations o WHERE o.delegation_id=r.delegation_id "
    "AND o.receipt_id=r.receipt_id) "
    "AND b.rowid=(SELECT max(latest.rowid) FROM swarm_coordination_results prior "
    "JOIN swarm_coordination_batches latest ON latest.id=prior.batch_id "
    "WHERE prior.delegation_id=r.delegation_id AND prior.receipt_id=r.receipt_id) "
)


def result_recovery_teams(db):
    return rows(
        db,
        "SELECT DISTINCT g.id,g.owner_id FROM swarm_groups g JOIN swarm_goal_delegations d "
        "ON d.swarm_id=g.id AND d.revoked_ms IS NULL WHERE g.archived=0 AND g.paused=0 "
        "AND (EXISTS(SELECT 1"
        + UNOBSERVED_DELIVERIES
        + "AND b.delegation_id=d.id AND t.state IN ('completed','failed','cancelled','interrupted')) "
        "OR EXISTS(SELECT 1" + _MISSING_RESULT_DELIVERIES + "AND b.delegation_id=d.id))",
    )


def recoverable(db, delegation, *, limit):
    reconcile_result_deliveries(db, delegation["id"])
    reconcile_result_observations(db, delegation["id"])
    result = []
    for delivery in rows(
        db,
        "SELECT r.receipt_id,r.payload_json,b.swarm_id,b.delegation_id"
        + UNOBSERVED_DELIVERIES
        + "AND r.delegation_id=? AND t.state IN ('completed','failed','cancelled','interrupted') "
        "AND (NOT EXISTS(SELECT 1 FROM jobs j WHERE j.kind='turn.run' AND j.aggregate_id=t.id "
        "AND json_extract(j.payload_json,'$.resultRedelivery')=1) OR t.finished_ms<=?) "
        "AND NOT EXISTS(SELECT 1 FROM swarm_coordination_results prior "
        "JOIN swarm_coordination_batches previous ON previous.id=prior.batch_id "
        "JOIN tool_calls x ON x.turn_id=previous.turn_id "
        "WHERE prior.delegation_id=r.delegation_id AND prior.receipt_id=r.receipt_id "
        "AND x.effect='write' AND x.state IN ('planned','running','unknown')) "
        "AND (SELECT count(*) FROM swarm_coordination_results prior "
        "WHERE prior.delegation_id=r.delegation_id AND prior.receipt_id=r.receipt_id)<4 "
        "ORDER BY r.receipt_id",
        (delegation["id"], now_ms() - 60_000),
    ):
        item = _delivery_result(db, delivery, strict_source=False)
        if item:
            result.append(item)
            if len(result) == limit:
                break
    return result


def freeze(db, batch_id, delegation_id, results):
    for item in results:
        receipt = item["executionReceipt"]
        receipt_for_run(db, receipt["taskId"], receipt["runId"], reconcile=True)
        db.execute(
            "INSERT INTO swarm_coordination_results(batch_id,delegation_id,receipt_id,payload_json) "
            "VALUES(?,?,?,?) ON CONFLICT(batch_id,receipt_id) DO NOTHING",
            (
                batch_id,
                delegation_id,
                receipt["receiptId"],
                encoded({key: item[key] for key in ("memberId", "originMessageId", "result")}),
            ),
        )


def _delivery_result(db, delivery, *, strict_source):
    item = json.loads(delivery["payload_json"])
    actual = row(
        db,
        "SELECT t.*,d.member_ids_json FROM events e JOIN tasks t ON t.id=e.task_id "
        "JOIN swarm_groups g ON g.id=? JOIN swarm_goal_delegations d ON d.id=? AND d.swarm_id=g.id "
        "WHERE e.id=? AND e.conversation_id=g.conversation_id "
        "AND t.origin_conversation_id=g.conversation_id AND t.owner_id=g.owner_id",
        (delivery["swarm_id"], delivery["delegation_id"], delivery["receipt_id"]),
    )
    if not actual:
        return None
    receipt = receipt_by_id(
        db, delivery["receipt_id"], actual["id"], actual["origin_conversation_id"]
    )
    if not receipt:
        return None
    revision = receipt.get("taskRevision")
    if private_round(db, actual["id"], revision):
        return None
    member = row(
        db,
        "SELECT m.id FROM swarm_members m WHERE m.swarm_id=? AND m.id IN (SELECT value FROM json_each(?)) "
        "AND m.id=COALESCE((SELECT b.member_id FROM swarm_work_items w "
        "JOIN swarm_member_work b ON b.work_id=w.id WHERE w.swarm_id=m.swarm_id AND w.task_id=?),"
        "(SELECT r.member_id FROM swarm_member_rounds r JOIN swarm_members original ON original.id=r.member_id "
        "WHERE r.task_id=? AND r.revision=? AND original.swarm_id=m.swarm_id ORDER BY r.id LIMIT 1),?)",
        (
            delivery["swarm_id"],
            actual["member_ids_json"],
            actual["id"],
            actual["id"],
            revision,
            item.get("memberId"),
        ),
    )
    if not member:
        return None
    origin = item.get("originMessageId")
    if revision == actual["revision"]:
        origin = actual["origin_message_id"]
    else:
        round_request = row(
            db,
            "SELECT source_message_id FROM swarm_member_rounds WHERE member_id=? AND task_id=? AND revision=?",
            (member["id"], actual["id"], revision),
        )
        if round_request and round_request["source_message_id"]:
            origin = round_request["source_message_id"]
    if not origin:
        return None
    if not source_available(db, actual, origin):
        if strict_source:
            raise DomainError("CONTEXT_SOURCE_FORGOTTEN", 409)
        return None
    result = _result_body_for_receipt(
        db, receipt, item.get("result"), actual["origin_conversation_id"]
    )
    if result is None:
        return None
    return {
        "memberId": member["id"],
        "taskId": actual["id"],
        "taskRevision": revision,
        "runId": receipt["runId"],
        "originMessageId": origin,
        "executionReceipt": receipt,
        "result": result,
    }


def _result_body_for_receipt(db, receipt, frozen_result, conversation_id):
    digest = receipt["resultSha256"]
    if isinstance(frozen_result, dict) and result_digest(frozen_result) == digest:
        return frozen_result
    stored = _stored(db, receipt["taskId"], receipt["runId"], required=False)
    if stored and stored[1]["resultSha256"] == digest:
        return json.loads(stored[0]["result_json"])
    for copy in rows(
        db,
        "SELECT json_extract(payload_json,'$.result') AS result_json FROM swarm_coordination_results "
        "WHERE receipt_id=? AND json_type(payload_json,'$.result')='object'",
        (receipt["receiptId"],),
    ):
        result = json.loads(copy["result_json"])
        if result_digest(result) == digest:
            return result
    for value in rows(
        db,
        "SELECT payload_json FROM events WHERE conversation_id=? AND task_id=? "
        "AND json_extract(payload_json,'$.runId')=? AND kind IN "
        "('task.execution_reconciled','task.interrupted','task.failed','task.cancelled',"
        "'task.succeeded','task.waiting_user') ORDER BY id DESC",
        (conversation_id, receipt["taskId"], receipt["runId"]),
    ):
        payload = json.loads(value["payload_json"])
        for result in (payload.get("previousResult"), payload.get("result")):
            if isinstance(result, dict) and result_digest(result) == digest:
                return result
    return None


_MISSING_RESULT_DELIVERIES = (
    " FROM swarm_coordination_batches b JOIN swarm_groups g ON g.id=b.swarm_id "
    "JOIN events q ON q.turn_id=b.turn_id AND q.conversation_id=g.conversation_id "
    "JOIN json_each(q.payload_json,'$.resultReceiptIds') ids "
    "WHERE q.kind='swarm.coordination.queued' AND ids.type='integer' "
    "AND json_extract(q.payload_json,'$.batchId')=b.id "
    "AND json_extract(q.payload_json,'$.swarmId')=b.swarm_id "
    "AND NOT EXISTS(SELECT 1 FROM swarm_coordination_results r "
    "WHERE r.batch_id=b.id AND r.receipt_id=ids.value)"
)


def frozen(db, batch_id):
    result = []
    for delivery in rows(
        db,
        "SELECT r.receipt_id,r.payload_json,b.swarm_id,b.delegation_id FROM swarm_coordination_results r "
        "JOIN swarm_coordination_batches b ON b.id=r.batch_id WHERE r.batch_id=? "
        "UNION SELECT ids.value,'{}',b.swarm_id,b.delegation_id"
        + _MISSING_RESULT_DELIVERIES
        + "AND b.id=? ORDER BY 1",
        (batch_id, batch_id),
    ):
        item = _delivery_result(db, delivery, strict_source=True)
        if item is None:
            raise DomainError("SWARM_COORDINATION_RESULT_EVIDENCE_UNAVAILABLE", 409)
        result.append(item)
    return result


def reconcile_result_deliveries(db, delegation_id, *, batch_id=None):
    scope = "AND b.id=?" if batch_id else ""
    args = (delegation_id, batch_id) if batch_id else (delegation_id,)
    for delivery in rows(
        db,
        "SELECT DISTINCT b.id, ids.value AS receipt_id,'{}' AS payload_json,b.swarm_id,b.delegation_id"
        + _MISSING_RESULT_DELIVERIES
        + "AND b.delegation_id=? "
        + scope,
        args,
    ):
        item = _delivery_result(db, delivery, strict_source=False)
        if item:
            freeze(db, delivery["id"], delegation_id, [item])


def task_status_receipts(db, value, message_id, content, *, strict_source=True):
    stored = row(
        db,
        "SELECT x.arguments_json,native_content(m.content_json) AS body FROM tool_calls x JOIN messages m ON m.id=x.result_message_id "
        "WHERE m.id=? AND x.turn_id=? AND x.tool_name='task_status' AND x.state='succeeded' "
        "AND m.conversation_id=? AND m.deleted_ms IS NULL AND m.status!='deleted' "
        "AND NOT EXISTS(SELECT 1 FROM context_omissions o WHERE o.owner_id=? AND o.message_id=m.id)",
        (message_id, value["turn_id"], value["conversation_id"], value["owner_id"]),
    )
    if (
        not stored
        or json.loads(stored["body"]).get("text") != content
        or json.loads(stored["arguments_json"]).get("includeResult") is not True
    ):
        return []
    try:
        tasks = json.loads(content)
    except (ValueError, TypeError):
        return []
    if not isinstance(tasks, list):
        return []
    scope = (value["swarm_id"], value["delegation"]["member_ids_json"])
    allowed = {
        item["task_id"]
        for item in rows(
            db,
            "SELECT w.task_id FROM swarm_members m JOIN swarm_work_items w ON w.id=m.current_work_id "
            "WHERE m.swarm_id=? AND m.id IN (SELECT value FROM json_each(?))",
            scope,
        )
    }
    if not strict_source:
        allowed.update(
            item["task_id"]
            for item in rows(
                db,
                "SELECT DISTINCT r.task_id FROM swarm_member_rounds r JOIN swarm_members m ON m.id=r.member_id "
                "WHERE m.swarm_id=? AND m.id IN (SELECT value FROM json_each(?))",
                scope,
            )
        )
    result = []
    for task in tasks:
        if (
            not isinstance(task, dict)
            or task.get("id") not in allowed
            or task.get("contextExcluded")
        ):
            continue
        actual_task = row(db, "SELECT * FROM tasks WHERE id=?", (task["id"],))
        if not actual_task or not source_available(db, actual_task, task.get("origin_message_id")):
            if strict_source:
                raise DomainError("CONTEXT_SOURCE_FORGOTTEN", 409)
            continue
        receipt = (task.get("latestAttempt") or {}).get("executionReceipt")
        if not isinstance(receipt, dict) or type(receipt.get("receiptId")) is not int:
            continue
        if (
            not isinstance(task.get("executorResult"), dict)
            or result_digest(task["executorResult"]) != receipt.get("resultSha256")
            or receipt.get("taskId") != task["id"]
            or receipt.get("taskRevision") != task.get("revision")
            or receipt.get("runId") != task["latestAttempt"].get("runId")
        ):
            continue
        actual = receipt_by_id(db, receipt["receiptId"], task["id"], value["conversation_id"])
        if receipt == actual:
            result.append(receipt["receiptId"])
    return result


def task_status_observation_valid(db, value, proof, *, strict_source=True):
    receipt_id, message_id = proof.get("receiptId"), proof.get("messageId")
    if type(receipt_id) is not int or not isinstance(message_id, str):
        return False
    source = row(
        db, "SELECT native_content(content_json) AS body FROM messages WHERE id=?", (message_id,)
    )
    content = json.loads(source["body"]).get("text") if source else None
    return (
        isinstance(content, str)
        and hashlib.sha256(content.encode()).hexdigest() == proof.get("sha256")
        and receipt_id
        in task_status_receipts(db, value, message_id, content, strict_source=strict_source)
    )


def reconcile_result_observations(db, delegation_id):
    # Only a recorded prompt, not a queued batch or a tool invocation, proves retrieval.
    for manifest in rows(
        db,
        "SELECT b.swarm_id,b.turn_id,p.id AS manifest_id,g.conversation_id,g.owner_id,d.member_ids_json,"
        "CAST(proof.value AS TEXT) AS proof_json FROM swarm_coordination_batches b "
        "JOIN swarm_goal_delegations d ON d.id=b.delegation_id JOIN swarm_groups g ON g.id=b.swarm_id "
        "JOIN turns t ON t.id=b.turn_id AND t.conversation_id=g.conversation_id "
        "JOIN prompt_manifests p ON p.turn_id=t.id "
        "JOIN json_each(p.parts_json,'$.executionResultEvidence') proof "
        "WHERE b.delegation_id=? AND json_extract(p.parts_json,'$.coordinationEvidence.batchId')=b.id "
        "AND proof.type='object' AND json_type(proof.value,'$.receiptId')='integer' "
        "AND NOT EXISTS(SELECT 1 FROM swarm_result_observations o WHERE o.delegation_id=b.delegation_id "
        "AND o.manifest_id=p.id AND o.receipt_id=json_extract(proof.value,'$.receiptId'))",
        (delegation_id,),
    ):
        proof = json.loads(manifest["proof_json"])
        value = {**manifest, "delegation": {"member_ids_json": manifest["member_ids_json"]}}
        if task_status_observation_valid(db, value, proof, strict_source=False):
            record_result_observations(
                db,
                delegation_id,
                manifest["manifest_id"],
                {proof["receiptId"]: {**proof, "kind": "task_status"}},
            )
    db.execute(
        "INSERT INTO swarm_result_observations(delegation_id,receipt_id,manifest_id,source_json) "
        "SELECT b.delegation_id,r.receipt_id,p.id,json_object('batchId',b.id,'kind','coordination_batch') "
        "FROM swarm_coordination_batches b JOIN swarm_coordination_results r ON r.batch_id=b.id "
        "JOIN prompt_manifests p ON p.turn_id=b.turn_id JOIN events e ON e.id=r.receipt_id "
        "JOIN swarm_groups g ON g.id=b.swarm_id JOIN tasks t ON t.id=e.task_id "
        "WHERE b.delegation_id=? AND json_extract(p.parts_json,'$.coordinationEvidence.batchId')=b.id "
        "AND e.kind=? AND e.conversation_id=g.conversation_id AND t.owner_id=g.owner_id "
        "AND t.origin_conversation_id=g.conversation_id "
        "AND r.receipt_id IN (SELECT value FROM json_each(p.parts_json,'$.coordinationEvidence.resultReceiptIds') "
        "WHERE type='integer') AND NOT EXISTS(SELECT 1 FROM swarm_result_observations o "
        "WHERE o.delegation_id=b.delegation_id AND o.receipt_id=r.receipt_id AND o.manifest_id=p.id) "
        "ON CONFLICT(delegation_id,receipt_id,manifest_id) DO NOTHING",
        (delegation_id, KIND),
    )


def record_result_observations(db, delegation_id, manifest_id, observations):
    db.executemany(
        "INSERT INTO swarm_result_observations(delegation_id,receipt_id,manifest_id,source_json) VALUES(?,?,?,?) "
        "ON CONFLICT(delegation_id,receipt_id,manifest_id) DO NOTHING",
        [
            (delegation_id, receipt_id, manifest_id, encoded(source))
            for receipt_id, source in observations.items()
        ],
    )


def reconcile_rounds(db, *, task_id=None, member_id=None, swarm_id=None):
    # An attempt proves the revision existed. Only the task or its applied steer proves its request.
    db.execute(
        """
        INSERT INTO swarm_member_rounds(
            member_id,task_id,revision,source_message_id,request_text,created_ms,legacy
        )
        SELECT b.member_id,t.id,a.task_revision,source.id,
            CASE WHEN source.id IS NOT NULL THEN
                COALESCE(json_extract(j.payload_json,'$.executionText'),
                         json_extract(j.payload_json,'$.text'),
                         CASE WHEN t.revision=a.task_revision
                              THEN json_extract(t.intent_json,'$.goal') END)
            END,
            COALESCE(j.available_ms,a.started_ms,t.created_ms),
            CASE WHEN source.id IS NULL THEN 1 ELSE 0 END
        FROM swarm_member_work b JOIN swarm_work_items w ON w.id=b.work_id
        JOIN tasks t ON t.id=w.task_id JOIN task_attempts a ON a.task_id=t.id
        LEFT JOIN jobs j ON j.id=substr(a.launch_id,length('task-revision:')+1)
            AND j.kind='task.steer' AND j.aggregate_id=t.id AND j.state='done'
            AND json_extract(j.payload_json,'$.appliedRevision')=a.task_revision
            AND json_extract(j.payload_json,'$.runId')=a.id
        LEFT JOIN messages source ON source.id=COALESCE(json_extract(j.payload_json,'$.messageId'),
            CASE WHEN t.revision=a.task_revision THEN t.origin_message_id END)
            AND source.conversation_id=t.origin_conversation_id
            AND source.deleted_ms IS NULL AND source.status!='deleted'
            AND NOT EXISTS(SELECT 1 FROM context_omissions o
                           WHERE o.owner_id=t.owner_id AND o.message_id=source.id)
        WHERE (? IS NULL OR t.id=?) AND (? IS NULL OR b.member_id=?) AND (? IS NULL OR w.swarm_id=?)
          AND a.attempt_no=(SELECT min(first.attempt_no) FROM task_attempts first
                            WHERE first.task_id=t.id AND first.task_revision=a.task_revision)
        ORDER BY t.created_ms,t.id,a.task_revision
        ON CONFLICT(member_id,task_id,revision) DO UPDATE SET
            source_message_id=excluded.source_message_id,request_text=excluded.request_text,legacy=0
        WHERE excluded.source_message_id IS NOT NULL
          AND (swarm_member_rounds.source_message_id IS NOT excluded.source_message_id
               OR swarm_member_rounds.request_text IS NOT excluded.request_text)
        """,
        (task_id, task_id, member_id, member_id, swarm_id, swarm_id),
    )


def _deliver_handoff(db, post_id, main_id, member_id):
    db.execute(
        "INSERT INTO swarm_inbox(post_id,main_conversation_id,member_id,created_ms) "
        "SELECT id,?,?,created_ms FROM swarm_posts WHERE id=? ON CONFLICT DO NOTHING",
        (main_id, member_id, post_id),
    )


def mentioned_targets_for_post(db, group, post_id):
    """Return active member IDs and Main flag explicitly @mentioned in a public post."""
    post = row(
        db,
        "SELECT p.text,r.author_member_id,r.author_kind FROM swarm_posts p "
        "LEFT JOIN swarm_post_routes r ON r.post_id=p.id "
        "WHERE p.id=? AND p.swarm_id=? AND p.private_member_id IS NULL",
        (post_id, group["id"]),
    )
    if not post or "@" not in (post["text"] or ""):
        return {"members": [], "main": False}
    from roami_agent.storage.swarm_mentions import extract_mentions

    members = rows(
        db,
        "SELECT id,name,current_work_id AS workId,retired_ms AS retiredAtMs,intake_paused AS intakePaused "
        "FROM swarm_members WHERE swarm_id=? AND retired_ms IS NULL ORDER BY rowid",
        (group["id"],),
    )
    mentions = extract_mentions(post["text"], {"members": members, "work": []})
    author_id = post["author_member_id"]
    result = []
    for target in mentions["targets"]:
        member = target["member"]
        if (
            member
            and member["id"] != author_id
            and member.get("retiredAtMs") is None
            and not member.get("intakePaused")
        ):
            result.append(member["id"])
    return {"members": result, "main": bool(mentions["main"] and post["author_kind"] != "main")}


def mentioned_member_ids_for_post(db, group, post_id):
    """Return active member IDs explicitly @mentioned in a public post (excluding author)."""
    return mentioned_targets_for_post(db, group, post_id)["members"]


def project_post_handoffs(db, group, post_id):
    route = row(
        db,
        "SELECT r.*,p.author_kind AS parent_kind,p.author_member_id AS parent_member_id "
        "FROM swarm_post_routes r LEFT JOIN swarm_post_routes p ON p.post_id=r.reply_to_post_id "
        "JOIN swarm_posts post ON post.id=r.post_id AND post.private_member_id IS NULL "
        "WHERE r.post_id=? AND r.swarm_id=?",
        (post_id, group["id"]),
    )
    if not route:
        return False
    author, recipient = route["author_member_id"], route["recipient_member_id"]
    kind, author_kind = route["kind"], route["author_kind"]
    main_id = group["conversation_id"]
    to_main = False
    to_members = []
    if recipient and recipient != author:
        to_members.append(recipient)
    if kind in {"question", "blocker", "handoff"}:
        to_main = author_kind != "main"
    elif kind == "reply":
        parent = route["parent_member_id"]
        if (
            not to_members
            and parent
            and parent != author
            and row(db, "SELECT 1 FROM swarm_members WHERE id=? AND retired_ms IS NULL", (parent,))
        ):
            to_members.append(parent)
        to_main = not to_members and route["parent_kind"] == "main" and author_kind != "main"
        settle_handoffs(db, group["id"], post_id=route["reply_to_post_id"])
    mentioned = mentioned_targets_for_post(db, group, post_id)
    for mentioned_id in mentioned["members"]:
        if mentioned_id not in to_members:
            to_members.append(mentioned_id)
    if mentioned["main"] and author_kind != "main":
        to_main = True
    if not to_members and not to_main:
        return False
    for member_id in to_members:
        _deliver_handoff(db, post_id, None, member_id)
    if to_main:
        _deliver_handoff(db, post_id, main_id, None)
    return to_main and author_kind == "member"


def settle_handoffs(db, swarm_id, *, post_id=None):
    # The first scoped reply is the authority. Replaying the projection cannot change it.
    return db.execute(
        "WITH answers AS MATERIALIZED ("
        "SELECT i.id,MIN(r.post_id) AS answer FROM swarm_post_routes r "
        "JOIN swarm_inbox i ON i.post_id=r.reply_to_post_id JOIN swarm_groups g ON g.id=r.swarm_id "
        "WHERE r.swarm_id=? AND r.kind='reply' AND i.handled_post_id IS NULL "
        "AND (? IS NULL OR i.post_id=?) "
        "AND ((r.author_kind='member' AND r.author_member_id=i.member_id) "
        "OR (r.author_kind='main' AND g.conversation_id=i.main_conversation_id)) GROUP BY i.id) "
        "UPDATE swarm_inbox SET handled_post_id=(SELECT answer FROM answers WHERE answers.id=swarm_inbox.id) "
        "WHERE id IN (SELECT id FROM answers)",
        (swarm_id, post_id, post_id),
    ).rowcount


def mark_handoffs_read(db, inbox_ids, stamp):
    return db.execute(
        "UPDATE swarm_inbox SET read_ms=? WHERE read_ms IS NULL "
        "AND id IN (SELECT value FROM json_each(?))",
        (stamp, encoded(inbox_ids)),
    ).rowcount


def freeze_handoffs(db, batch_id, items):
    db.executemany(
        "INSERT INTO swarm_coordination_inputs(inbox_id,batch_id,payload_json) VALUES(?,?,'{}') "
        "ON CONFLICT(inbox_id) DO NOTHING",
        [(item["inboxId"], batch_id) for item in items],
    )


_HANDOFF_COLUMNS = (
    "SELECT i.id AS inboxId,p.id AS postId,p.text,r.kind,r.author_member_id AS memberId,"
    "p.task_id AS taskId,r.source_task_revision AS taskRevision,r.source_run_id AS runId "
)
_HANDOFF_SOURCE = (
    "FROM swarm_inbox i JOIN swarm_post_routes r ON r.post_id=i.post_id "
    "JOIN swarm_posts p ON p.id=i.post_id AND p.swarm_id=r.swarm_id "
)
_BATCH_HANDOFF_IDS = (
    "SELECT x.inbox_id FROM swarm_coordination_inputs x WHERE x.batch_id=b.id "
    "UNION SELECT keys.value FROM events e, json_each(e.payload_json,'$.inboxIds') keys "
    "WHERE e.kind='swarm.coordination.queued' AND e.turn_id=b.turn_id "
    "AND e.conversation_id=g.conversation_id AND json_extract(e.payload_json,'$.batchId')=b.id "
    "AND json_extract(e.payload_json,'$.swarmId')=b.swarm_id AND keys.type='integer'"
)


def recoverable_replies(db, swarm_id, main_id, delegation_id, *, post_id=None):
    return {
        item["postId"]: item
        for item in rows(
            db,
            "SELECT i.post_id AS postId,r.author_member_id AS memberId,"
            "'coordination:'||b.id||':reply:'||i.post_id AS messageKey "
            "FROM swarm_inbox i JOIN swarm_post_routes r ON r.post_id=i.post_id "
            "JOIN swarm_posts p ON p.id=i.post_id AND p.swarm_id=r.swarm_id "
            "JOIN swarm_members m ON m.id=r.author_member_id AND m.swarm_id=r.swarm_id "
            "JOIN swarm_work_items w ON w.id=m.current_work_id AND w.swarm_id=m.swarm_id "
            "JOIN tasks t ON t.id=p.task_id AND t.id=w.task_id "
            "JOIN swarm_groups g ON g.id=r.swarm_id "
            "JOIN swarm_coordination_batches b ON b.swarm_id=r.swarm_id "
            "AND i.id IN (" + _BATCH_HANDOFF_IDS + ") "
            "JOIN turns previous ON previous.id=b.turn_id AND previous.conversation_id=i.main_conversation_id "
            "JOIN conversations c ON c.id=previous.conversation_id AND c.active_branch_id=previous.branch_id "
            "JOIN swarm_goal_delegations d ON d.id=b.delegation_id AND d.swarm_id=b.swarm_id "
            "LEFT JOIN swarm_post_routes response ON response.post_id=COALESCE(i.handled_post_id,("
            "SELECT MIN(answer.post_id) FROM swarm_post_routes answer WHERE answer.swarm_id=r.swarm_id "
            "AND answer.reply_to_post_id=i.post_id AND answer.kind='reply' AND answer.author_kind='main')) "
            "WHERE i.main_conversation_id=? AND r.swarm_id=? AND d.id=? AND d.revoked_ms IS NULL "
            "AND r.author_kind='member' AND m.retired_ms IS NULL "
            "AND r.author_member_id IN (SELECT value FROM json_each(d.member_ids_json)) "
            "AND previous.state IN ('completed','failed','cancelled','interrupted') AND previous.finished_ms IS NOT NULL "
            "AND c.deleted_ms IS NULL AND t.owner_id=c.owner_id AND t.origin_conversation_id=c.id "
            "AND r.source_task_revision=t.revision AND r.source_run_id=("
            "SELECT id FROM task_attempts WHERE task_id=t.id AND task_revision=t.revision "
            "ORDER BY attempt_no DESC LIMIT 1) "
            "AND (response.post_id IS NULL OR (? IS NOT NULL AND response.swarm_id=r.swarm_id "
            "AND response.author_kind='main' AND response.reply_to_post_id=i.post_id "
            "AND response.message_key='coordination:'||b.id||':reply:'||i.post_id)) "
            "AND (? IS NULL OR i.post_id=?)",
            (main_id, swarm_id, delegation_id, post_id, post_id, post_id),
        )
    }


def current_handoffs(db, delegation, *, limit, inbox_id=None, unfrozen=True):
    return rows(
        db,
        _HANDOFF_COLUMNS
        + _HANDOFF_SOURCE
        + "JOIN swarm_members m ON m.id=r.author_member_id AND m.swarm_id=r.swarm_id "
        "JOIN swarm_work_items w ON w.id=m.current_work_id AND w.task_id=p.task_id AND w.swarm_id=r.swarm_id "
        "JOIN tasks t ON t.id=p.task_id "
        "WHERE i.main_conversation_id=? AND r.swarm_id=? AND i.handled_post_id IS NULL "
        "AND r.author_kind='member' AND r.author_member_id IN (SELECT value FROM json_each(?)) "
        "AND r.source_task_revision=t.revision "
        "AND r.source_run_id=(SELECT a.id FROM task_attempts a WHERE a.task_id=t.id "
        "AND a.task_revision=t.revision ORDER BY a.attempt_no DESC LIMIT 1) "
        "AND (? IS NULL OR i.id=?) "
        + (
            "AND NOT EXISTS(SELECT 1 FROM swarm_coordination_inputs v WHERE v.inbox_id=i.id) "
            if unfrozen
            else ""
        )
        + "ORDER BY i.id LIMIT ?",
        (
            delegation["mainConversationId"],
            delegation["swarm_id"],
            delegation["member_ids_json"],
            inbox_id,
            inbox_id,
            limit,
        ),
    )


def batch_handoffs(db, batch_id, *, repair=False):
    items = rows(
        db,
        _HANDOFF_COLUMNS
        + _HANDOFF_SOURCE
        + "JOIN swarm_coordination_batches b ON b.swarm_id=r.swarm_id AND b.id=? "
        "JOIN swarm_groups g ON g.id=b.swarm_id AND g.conversation_id=i.main_conversation_id "
        "JOIN swarm_goal_delegations d ON d.id=b.delegation_id "
        "WHERE r.author_kind='member' AND r.author_member_id IN (SELECT value FROM json_each(d.member_ids_json)) "
        "AND i.id IN (" + _BATCH_HANDOFF_IDS + ") ORDER BY i.id",
        (batch_id,),
    )
    if repair and items:
        available = rows(
            db,
            "SELECT id FROM swarm_inbox WHERE handled_post_id IS NULL AND id IN (SELECT value FROM json_each(?))",
            (encoded([item["inboxId"] for item in items]),),
        )
        selected = {item["id"] for item in available}
        freeze_handoffs(db, batch_id, [item for item in items if item["inboxId"] in selected])
    return items


def reconcile_team_handoffs(db, delegation):
    # A missing projection must retain its original batch and stay out of a new turn.
    for batch in rows(
        db,
        "SELECT DISTINCT b.id FROM swarm_coordination_batches b "
        "JOIN swarm_groups g ON g.id=b.swarm_id "
        "JOIN events e ON e.turn_id=b.turn_id AND e.conversation_id=g.conversation_id "
        "JOIN json_each(e.payload_json,'$.inboxIds') x "
        "JOIN swarm_inbox i ON i.id=x.value AND i.main_conversation_id=g.conversation_id "
        "LEFT JOIN swarm_coordination_inputs h ON h.inbox_id=i.id "
        "WHERE b.swarm_id=? AND e.kind='swarm.coordination.queued' AND x.type='integer' "
        "AND i.handled_post_id IS NULL AND h.inbox_id IS NULL",
        (delegation["swarm_id"],),
    ):
        batch_handoffs(db, batch["id"], repair=True)
