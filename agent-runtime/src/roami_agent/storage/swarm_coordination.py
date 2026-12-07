"""Freeze one inbox batch and its original Main turn in the same transaction."""

import json

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage import swarm_goal_pulse as pulse
from roami_agent.storage.context_admission import assert_context_admitted
from roami_agent.storage.database import event, row
from roami_agent.storage.swarm_coordination_admission import batch_context, for_turn
from roami_agent.storage.swarm_delegations import current_delegation
from roami_agent.storage.swarm_repository import changed, group
from roami_agent.storage.swarm_state_machine import (
    batch_handoffs,
    current_handoffs,
    freeze,
    freeze_handoffs,
    frozen,
    mark_handoffs_read,
    pending,
    reconcile_result_deliveries,
    reconcile_team_handoffs,
    recoverable,
    settle_handoffs,
)
from roami_agent.storage.swarm_work_pause import active_pause
from roami_agent.storage.transcript_repository import assert_main_idle


def enqueue(
    db,
    owner,
    swarm_id,
    *,
    limit=20,
    initial_goal_id=None,
    schedule_trigger=None,
    schedule_focus=None,
    result_redelivery=False,
    pulse_occurrence=None,
    approval_resume=None,
):
    if type(limit) is not int or not 1 <= limit <= 100:
        raise DomainError("INVALID_SWARM_COORDINATION")
    occurrence = None
    if pulse_occurrence is None:
        delegation = current_delegation(db, owner, swarm_id)
    else:
        if initial_goal_id is not None or schedule_trigger is not None or result_redelivery:
            raise DomainError("INVALID_SWARM_COORDINATION")
        occurrence = pulse.PulseOccurrence(*pulse_occurrence)
        goal = row(
            db,
            "SELECT 1 FROM swarm_goal_pulse p JOIN swarm_groups g ON g.id=p.swarm_id "
            "WHERE p.id=? AND p.swarm_id=? AND g.owner_id=?",
            (occurrence.goal_id, swarm_id, owner),
        )
        if goal is None:
            raise DomainError("SWARM_PULSE_NOT_CURRENT", 409)
        if saved := pulse.admission(db, occurrence):
            return saved
        current = pulse.assert_current(db, occurrence)
        delegation = pulse.authorize(db, owner, swarm_id, current["delegation_id"])
        if active_pause(db, swarm_id) or current["breaker_opened_ms"] is not None:
            raise DomainError("SWARM_COORDINATION_PAUSED", 409)
    if initial_goal_id is not None and initial_goal_id != delegation["id"]:
        raise DomainError("SWARM_DELEGATION_REQUIRED", 409)
    if approval_resume is not None and approval_resume["delegationId"] != delegation["id"]:
        raise DomainError("SWARM_DELEGATION_REQUIRED", 409)
    conversation = row(
        db, "SELECT * FROM conversations WHERE id=?", (delegation["mainConversationId"],)
    )
    assert_main_idle(db, conversation)
    results = (
        recoverable(db, delegation, limit=limit)
        if result_redelivery
        else pending(db, delegation, limit=limit, reconcile=True)
    )
    settle_handoffs(db, swarm_id)
    if not result_redelivery:
        reconcile_team_handoffs(db, delegation)
    items = (
        [] if result_redelivery else current_handoffs(db, delegation, limit=limit - len(results))
    )
    if (
        not items
        and not results
        and initial_goal_id is None
        and schedule_trigger is None
        and approval_resume is None
    ):
        return None
    batch_id, turn_id, stamp = identity(), identity(), now_ms()
    db.execute(
        "INSERT INTO turns(id,conversation_id,branch_id,trigger_kind,state,created_ms) "
        "VALUES(?,?,?,'continuation','queued',?)",
        (turn_id, conversation["id"], conversation["active_branch_id"], stamp),
    )
    db.execute(
        "INSERT INTO swarm_coordination_batches(id,swarm_id,delegation_id,turn_id,created_ms) "
        "VALUES(?,?,?,?,?)",
        (batch_id, swarm_id, delegation["id"], turn_id, stamp),
    )
    if occurrence is not None:
        pulse.record_admission(db, occurrence, batch_id, turn_id, stamp)
    freeze_handoffs(db, batch_id, items)
    freeze(db, batch_id, delegation["id"], results)
    db.execute(
        "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
        "VALUES(?,'turn.run',?,?,?,'queued',?)",
        (
            identity(),
            turn_id,
            "swarm.coordination:" + batch_id,
            encoded(
                {
                    "coordinationBatchId": batch_id,
                    **({"resultRedelivery": True} if result_redelivery else {}),
                    **({"initialGoalId": initial_goal_id} if initial_goal_id else {}),
                    **({"approvalResume": approval_resume} if approval_resume else {}),
                    **({"scheduleFocus": schedule_focus} if schedule_focus else {}),
                    **(
                        {"scheduleTrigger": schedule_trigger}
                        if schedule_trigger is not None
                        else {}
                    ),
                }
            ),
            stamp,
        ),
    )
    event(
        db,
        conversation["id"],
        "swarm.coordination.queued",
        {
            "swarmId": swarm_id,
            "batchId": batch_id,
            "inboxIds": [item["inboxId"] for item in items],
            "resultReceiptIds": [item["executionReceipt"]["receiptId"] for item in results],
        },
        turn_id=turn_id,
    )
    return {"batchId": batch_id, "turnId": turn_id}


def admitted_batch(db, owner, turn_id, *, lease_epoch=None, repair=False):
    value = batch_context(db, owner, turn_id, lease_epoch=lease_epoch)
    assert_context_admitted(db, {"id": turn_id, "owner_id": owner})
    if repair:
        reconcile_result_deliveries(db, value["delegation_id"], batch_id=value["id"])
    items = batch_handoffs(db, value["id"], repair=repair)
    start = row(
        db,
        "SELECT id FROM jobs WHERE kind='turn.run' AND aggregate_id=? "
        "AND json_extract(payload_json,'$.initialGoalId')=?",
        (turn_id, value["delegation_id"]),
    )
    tick = row(
        db,
        "SELECT json_extract(payload_json,'$.scheduleTrigger') AS slot, "
        "json_extract(payload_json,'$.scheduleFocus') AS focus, "
        "json_extract(payload_json,'$.resultRedelivery') AS redelivery, "
        "json_extract(payload_json,'$.approvalResume') AS approval_resume FROM jobs "
        "WHERE kind='turn.run' AND aggregate_id=?",
        (turn_id,),
    )
    return {
        **value,
        "delegation": value["delegation"],
        "inputs": items,
        "results": frozen(db, value["id"]),
        **({"pulseId": value["pulse_id"]} if value.get("pulse_id") else {}),
        **({"resultRedelivery": True} if tick and tick["redelivery"] else {}),
        **({"initialGoal": True} if start else {}),
        **({"scheduleTrigger": json.loads(tick["slot"])} if tick and tick["slot"] else {}),
        **({"scheduleFocus": json.loads(tick["focus"])} if tick and tick["focus"] else {}),
        **(
            {"approvalResume": json.loads(tick["approval_resume"])}
            if tick and tick["approval_resume"]
            else {}
        ),
    }


def origin(db, turn):
    value = for_turn(db, turn)
    if value is None:
        return None
    assert_context_admitted(db, turn)
    delegation = value["delegation"]
    return {"id": delegation["source_message_id"], "text": delegation["source_quote"]}


def evidence(value):
    delegation = value["delegation"]
    return {
        "batchId": value["id"],
        "swarmId": value["swarm_id"],
        "delegationId": delegation["id"],
        "delegationRevision": delegation["revision"],
        "sourceMessageId": delegation["source_message_id"],
        "inboxIds": [item["inboxId"] for item in value["inputs"]],
        "resultReceiptIds": [
            item["executionReceipt"]["receiptId"] for item in value.get("results", [])
        ],
        **({"initialGoal": True} if value.get("initialGoal") else {}),
        **({"pulseId": value["pulseId"]} if value.get("pulseId") else {}),
        **({"scheduleTrigger": value["scheduleTrigger"]} if "scheduleTrigger" in value else {}),
        **({"approvalResume": value["approvalResume"]} if "approvalResume" in value else {}),
    }


def record_retrieval(db, turn, projected):
    if turn.get("trigger_kind") != "continuation" or not row(
        db,
        "SELECT name FROM sqlite_master WHERE type='table' AND name='swarm_coordination_batches'",
    ):
        return None
    if for_turn(db, turn) is None:
        return None
    value = admitted_batch(
        db, turn["owner_id"], turn["id"], lease_epoch=turn["lease_epoch"], repair=True
    )
    actual = evidence(value)
    if projected != actual:
        raise DomainError("SWARM_COORDINATION_CONTEXT_MISMATCH", 409)
    if mark_handoffs_read(db, actual["inboxIds"], now_ms()):
        changed(db, group(db, turn["owner_id"], value["swarm_id"]), "swarm.inbox.read")
    return actual
