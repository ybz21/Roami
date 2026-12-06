"""Preserve result notification identity until the original Main consumes the fact."""

import json
import logging

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.control_retry import defer_control
from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_delegations import current_delegation
from roami_agent.storage.swarm_private_rounds import private_round
from roami_agent.storage.swarm_state_machine import (
    receipt_for_run,
    reconcile_result_deliveries,
    reconcile_result_observations,
)

KIND = "swarm.coordinate"
log = logging.getLogger(__name__)


def _delegation(db, task, run):
    candidates = rows(
        db,
        "SELECT m.swarm_id,m.id AS member_id FROM swarm_members m "
        "JOIN swarm_work_items w ON w.id=m.current_work_id AND w.task_id=? "
        "JOIN swarm_groups g ON g.id=m.swarm_id AND g.owner_id=? "
        "WHERE g.conversation_id=? "
        "AND EXISTS(SELECT 1 FROM swarm_goal_delegations d WHERE d.swarm_id=g.id AND d.revoked_ms IS NULL)",
        (task["id"], task["owner_id"], task["origin_conversation_id"]),
    )
    valid = []
    for candidate in candidates:
        try:
            delegation = current_delegation(
                db, task["owner_id"], candidate["swarm_id"], allow_paused=True
            )
        except DomainError as exc:
            if exc.code not in {
                "CONVERSATION_NOT_FOUND",
                "SWARM_NOT_FOUND",
                "SWARM_PROJECT_REQUIRED",
                "SWARM_PROJECT_SCOPE_CONFLICT",
                "SWARM_PROJECT_SCOPE_REQUIRED",
                "SWARM_COORDINATION_PAUSED",
                "SWARM_DELEGATION_REQUIRED",
                "SWARM_DELEGATION_SOURCE_FORGOTTEN",
                "SWARM_DELEGATION_SOURCE_REQUIRED",
                "SWARM_DELEGATION_SOURCE_STOPPED",
            }:
                raise
            continue
        if candidate["member_id"] in json.loads(delegation["member_ids_json"]):
            valid.append(delegation)
    if len(valid) != 1:
        return None
    current = row(db, "SELECT revision FROM tasks WHERE id=?", (task["id"],))
    latest = row(
        db,
        "SELECT id FROM task_attempts WHERE task_id=? AND task_revision=? ORDER BY attempt_no DESC LIMIT 1",
        (task["id"], run["task_revision"]),
    )
    if (
        not current
        or current["revision"] != run["task_revision"]
        or not latest
        or latest["id"] != run["id"]
    ):
        return None
    return valid[0]


def _original_authority(db, task, authorization):
    value = row(
        db,
        "SELECT d.*,CASE WHEN g.scope_kind='project' THEN g.scope_id END AS project_id,g.conversation_id FROM swarm_goal_delegations d "
        "JOIN swarm_groups g ON g.id=d.swarm_id AND g.owner_id=? WHERE d.id=? AND d.swarm_id=?",
        (task["owner_id"], authorization.get("delegationId"), authorization.get("swarmId")),
    )
    member = row(
        db,
        "SELECT m.id FROM swarm_members m JOIN swarm_member_work b ON b.member_id=m.id "
        "JOIN swarm_work_items w ON w.id=b.work_id WHERE m.id=? AND m.swarm_id=? AND w.task_id=?",
        (authorization.get("memberId"), authorization.get("swarmId"), task["id"]),
    )
    if (
        not value
        or not member
        or any(
            (
                value["conversation_id"] != task["origin_conversation_id"],
                value["project_id"] != authorization.get("projectId"),
                task["id"] != authorization.get("taskId"),
                value["source_message_id"] != authorization.get("sourceMessageId"),
                value["source_sha256"] != authorization.get("sourceSha256"),
                value["source_quote"] != authorization.get("goalQuote"),
                member["id"] not in json.loads(value["member_ids_json"]),
            )
        )
    ):
        raise DomainError("SWARM_COORDINATION_SCOPE_CONFLICT", 403)
    return value


def route(db, task, run, completion, completion_key, *, emit_event):
    receipt = completion.get("executionReceipt")
    if not receipt or private_round(db, task["id"], run["task_revision"]):
        return False
    existing = row(db, "SELECT * FROM jobs WHERE dedupe_key=?", (completion_key,))
    if existing and existing["kind"] != KIND:
        return False
    authorization = json.loads(task["intent_json"]).get("coordinationAuthorization")
    delegation = (
        _original_authority(db, task, authorization)
        if authorization
        else _delegation(db, task, run)
    )
    if delegation is None:
        return False
    actual = receipt_for_run(db, task["id"], run["id"], reconcile=True)
    if not actual or {**receipt, "receiptId": actual["receiptId"]} != actual:
        return False
    receipt = actual
    completion = {**completion, "executionReceipt": actual}
    key = completion_key
    if existing and json.loads(existing["payload_json"])["executionReceipt"] != receipt:
        key += ":receipt:" + str(receipt["receiptId"])
    payload = {
        "swarmId": delegation["swarm_id"],
        "delegationId": delegation["id"],
        "executionReceipt": receipt,
    }
    inserted = db.execute(
        "INSERT OR IGNORE INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) VALUES(?,?,?,?,?,'queued',?)",
        (identity(), KIND, task["id"], key, encoded(payload), now_ms()),
    ).rowcount
    if inserted:
        emit_event(
            db,
            task["origin_conversation_id"],
            "task." + completion["state"],
            completion,
            task_id=task["id"],
            key="coordination-completion:" + key,
        )
    return True


def _finish(db, job, payload, **receipt):
    result = {**payload, **receipt}
    db.execute(
        "UPDATE jobs SET state='done',payload_json=? WHERE id=?", (encoded(result), job["id"])
    )
    return result


def _defer(db, job, payload, code, *, blocked=False):
    delay = defer_control(db, job)
    if blocked and job["attempts"] in {0, 3, 6}:
        log.warning(
            "Team result delivery %s blocked by %s; retrying in %gs", job["id"], code, delay / 1000
        )
    return {**payload, "waiting": code}


def advance(db, job_id):
    job = row(db, "SELECT * FROM jobs WHERE id=? AND kind=?", (job_id, KIND))
    if not job:
        raise DomainError("SWARM_COORDINATION_RESULT_JOB_REQUIRED", 409)
    payload = json.loads(job["payload_json"])
    if job["state"] == "done":
        return payload
    if job["state"] not in {"queued", "running"}:
        raise DomainError("SWARM_COORDINATION_RESULT_JOB_NOT_CURRENT", 409)
    receipt = payload["executionReceipt"]
    task = row(db, "SELECT * FROM tasks WHERE id=?", (receipt["taskId"],))
    run = row(
        db,
        "SELECT * FROM task_attempts WHERE id=? AND task_id=?",
        (receipt["runId"], receipt["taskId"]),
    )
    if not task or not run or private_round(db, task["id"], run["task_revision"]):
        return _finish(db, job, payload, skipped="task_unavailable")
    delegation = _delegation(db, task, run)
    if (
        not delegation
        or delegation["id"] != payload["delegationId"]
        or delegation["swarm_id"] != payload["swarmId"]
    ):
        return _finish(db, job, payload, skipped="source_or_scope_unavailable")
    actual = receipt_for_run(db, task["id"], run["id"], reconcile=True)
    if not actual or {**receipt, "receiptId": actual["receiptId"]} != actual:
        return _finish(db, job, payload, skipped="result_superseded")
    receipt = actual
    payload["executionReceipt"] = actual
    reconcile_result_deliveries(db, delegation["id"])
    reconcile_result_observations(db, delegation["id"])
    observed = row(
        db,
        "SELECT manifest_id FROM swarm_result_observations WHERE delegation_id=? AND receipt_id=?",
        (delegation["id"], receipt["receiptId"]),
    )
    if observed:
        return _finish(db, job, payload, observedManifestId=observed["manifest_id"])
    delivery = row(
        db,
        "SELECT r.batch_id,b.turn_id,t.state FROM swarm_coordination_results r "
        "JOIN swarm_coordination_batches b ON b.id=r.batch_id JOIN turns t ON t.id=b.turn_id "
        "WHERE r.delegation_id=? AND r.receipt_id=? ORDER BY b.rowid DESC LIMIT 1",
        (delegation["id"], receipt["receiptId"]),
    )
    if delivery and delivery["state"] in {"queued", "running"}:
        return _finish(
            db,
            job,
            payload,
            batchId=delivery["batch_id"],
            turnId=delivery["turn_id"],
            observed=False,
        )
    from roami_agent.storage.swarm_coordination import enqueue

    db.execute("SAVEPOINT result_enqueue")
    try:
        batch = enqueue(db, task["owner_id"], payload["swarmId"], result_redelivery=bool(delivery))
    except DomainError as exc:
        db.execute("ROLLBACK TO result_enqueue")
        return _defer(
            db,
            job,
            payload,
            exc.code,
            blocked=exc.code not in {"MAIN_BUSY", "MAIN_WAITING_USER", "SWARM_COORDINATION_PAUSED"},
        )
    finally:
        db.execute("RELEASE result_enqueue")
    if batch is None:
        if delivery:
            return _finish(
                db,
                job,
                payload,
                batchId=delivery["batch_id"],
                turnId=delivery["turn_id"],
                observed=False,
            )
        return _finish(db, job, payload, skipped="result_not_pending")
    included = row(
        db,
        "SELECT 1 FROM swarm_coordination_results WHERE batch_id=? AND receipt_id=?",
        (batch["batchId"], receipt["receiptId"]),
    )
    if not included:
        return _defer(db, job, payload, "bounded_backlog")
    return _finish(
        db, job, payload, batchId=batch["batchId"], turnId=batch["turnId"], observed=False
    )
