"""Verify the result evidence actually included in a model prompt."""

import hashlib

from roami_agent.protocol.errors import DomainError
from roami_agent.storage.database import row
from roami_agent.storage.swarm_coordination_admission import for_turn
from roami_agent.storage.swarm_state_machine import (
    frozen,
    record_result_observations,
    task_status_observation_valid,
    task_status_receipts,
)


def status_evidence(db, turn, prompt):
    if turn.get("trigger_kind") != "continuation":
        return []
    value = for_turn(db, turn)
    if value is None:
        return []
    result = []
    for item in prompt:
        if item.get("role") != "tool" or not isinstance(item.get("content"), str):
            continue
        call = row(
            db,
            "SELECT result_message_id FROM tool_calls WHERE turn_id=? AND idempotency_key=? "
            "AND tool_name='task_status' AND state='succeeded'",
            (turn["id"], turn["id"] + ":" + str(item.get("tool_call_id"))),
        )
        if not call:
            continue
        for receipt_id in task_status_receipts(
            db, value, call["result_message_id"], item["content"]
        ):
            result.append(
                {
                    "receiptId": receipt_id,
                    "messageId": call["result_message_id"],
                    "sha256": hashlib.sha256(item["content"].encode()).hexdigest(),
                }
            )
    return result


def record_observations(db, turn, manifest_id, projected):
    if turn.get("trigger_kind") != "continuation":
        if projected:
            raise DomainError("SWARM_COORDINATION_CONTEXT_MISMATCH", 409)
        return
    value = for_turn(db, turn)
    if value is None:
        if projected:
            raise DomainError("SWARM_COORDINATION_CONTEXT_MISMATCH", 409)
        return
    observations = {
        item["executionReceipt"]["receiptId"]: {
            "kind": "coordination_batch",
            "batchId": value["id"],
        }
        for item in frozen(db, value["id"])
    }
    for item in projected or []:
        if not task_status_observation_valid(db, value, item):
            raise DomainError("SWARM_COORDINATION_CONTEXT_MISMATCH", 409)
        observations[item["receiptId"]] = {"kind": "task_status", **item}
    record_result_observations(db, value["delegation_id"], manifest_id, observations)
