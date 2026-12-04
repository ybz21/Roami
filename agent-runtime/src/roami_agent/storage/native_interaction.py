"""Expose an input wait without treating the native execution as stopped."""

import json

from roami_agent.storage.database import event, row

WAIT = "CLAUDE_GATEWAY_COMPATIBILITY_WAIT"


def native_interaction_code(db, task_id, run_id, revision):
    latest = row(
        db,
        "SELECT json_extract(payload_json,'$.code') AS code FROM events "
        "WHERE task_id=? AND kind='task.native_interaction' "
        "AND json_extract(payload_json,'$.runId')=? "
        "AND json_extract(payload_json,'$.revision')=? ORDER BY id DESC LIMIT 1",
        (task_id, run_id, revision),
    )
    return latest["code"] if latest else None


def retain_native_interaction(db, task, run, receipt, *, emit=event):
    observation = receipt.get("nativeInteraction")
    if (
        not isinstance(observation, dict)
        or receipt.get("state") != "running"
        or receipt.get("result") is not None
        or json.loads(task["intent_json"]).get("executor") != "claude"
    ):
        return
    code = observation.get("code")
    if code not in (None, WAIT):
        return
    current = row(
        db,
        "SELECT a.id,a.task_revision,a.session_id,a.agent_conversation_id "
        "FROM tasks t JOIN task_attempts a ON a.task_id=t.id AND a.task_revision=t.revision "
        "WHERE t.id=? AND t.owner_id=? AND t.state='running' "
        "ORDER BY a.attempt_no DESC LIMIT 1",
        (task["id"], task["owner_id"]),
    )
    binding = receipt.get("sessionBinding") or {}
    if (
        not isinstance(binding, dict)
        or not current
        or current["id"] != run["id"]
        or current["task_revision"] != run["task_revision"]
        or not current["session_id"]
        or current["session_id"] != receipt.get("session")
        or current["session_id"] != binding.get("id")
        or not current["agent_conversation_id"]
        or current["agent_conversation_id"] != binding.get("providerConversationId")
        or native_interaction_code(db, task["id"], run["id"], run["task_revision"]) == code
    ):
        return
    emit(
        db,
        task["origin_conversation_id"],
        "task.native_interaction",
        {"taskId": task["id"], "runId": run["id"], "revision": run["task_revision"], "code": code},
        task_id=task["id"],
    )
