"""Reconcile durable write calls using evidence bound to the original action."""

import hashlib
import json
from dataclasses import dataclass

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row, rows

NEEDS_HUMAN = "needs_human"
NOT_SUBMITTED = "confirmed_not_submitted"
DONE = "confirmed_done"
PROMPT_MISMATCH = "SESSION_PROMPT_MISMATCH"
CONFLICT = "CONFLICTING_ACTION_EVIDENCE"

_CALLS = (
    "SELECT x.id,x.turn_id,x.lease_epoch,x.native_launch_key,x.action_revision,x.action_sha256,"
    "x.idempotency_key,COALESCE(g.intent_id,x.idempotency_key) AS action_intent_id,"
    "x.tool_name,x.state,x.result_message_id,x.arguments_json AS arguments_body,"
    "c.owner_id,t.revision,t.lease_epoch AS turn_epoch,"
    "COALESCE((SELECT p.id FROM prompt_manifests p WHERE p.turn_id=t.id "
    "AND json_extract(p.parts_json,'$.responseMessageId')=x.assistant_message_id "
    "ORDER BY p.attempt_no DESC LIMIT 1),x.assistant_message_id) AS prompt_id,"
    "m.content_json AS result_body "
    "FROM tool_calls x JOIN turns t ON t.id=x.turn_id "
    "JOIN conversations c ON c.id=t.conversation_id "
    "LEFT JOIN approval_gate_claims g ON g.submission_evidence_key=x.id AND g.run_id=t.id "
    "LEFT JOIN messages m ON m.id=x.result_message_id AND m.turn_id=t.id AND m.branch_id=t.branch_id "
    "AND m.conversation_id=c.id AND m.role='tool' AND m.status='completed' AND m.deleted_ms IS NULL "
    "WHERE x.effect='write' AND "
)

RETENTION_CANDIDATES = (
    "SELECT r.* FROM tool_call_reconciliations r "
    "WHERE r.outcome!='needs_human' AND r.decided_ms<? "
    "AND NOT EXISTS(SELECT 1 FROM tool_calls x WHERE x.id=r.tool_call_id "
    "OR x.idempotency_key=r.intent_id) "
    "AND NOT EXISTS(SELECT 1 FROM resource_actions a JOIN resources q ON q.id=a.resource_id "
    "WHERE q.owner_id=r.owner_id AND (a.idempotency_key=r.intent_id "
    "OR substr(a.idempotency_key,1,length(r.intent_id)+1)=r.intent_id||':')) "
    "AND NOT EXISTS(SELECT 1 FROM messages m WHERE m.id=r.result_message_id) "
    "AND NOT EXISTS(SELECT 1 FROM action_intents i WHERE i.owner_id=r.owner_id "
    "AND (i.id=r.intent_id OR i.business_key=r.intent_id OR i.created_turn_id=r.turn_id)) "
    "AND NOT EXISTS(SELECT 1 FROM action_versions v JOIN action_intents i ON i.id=v.item_id "
    "WHERE i.owner_id=r.owner_id AND (v.id=r.intent_id OR v.created_turn_id=r.turn_id "
    "OR v.manifest_sha256=r.manifest_sha256)) "
    "AND NOT EXISTS(SELECT 1 FROM swarm_commands c WHERE c.owner_id=r.owner_id AND "
    "(c.command_key=r.intent_id OR EXISTS(SELECT 1 FROM "
    "json_tree(CASE WHEN json_valid(c.receipt_json) THEN c.receipt_json ELSE '{}' END) j "
    "WHERE j.type='text' AND j.value IN (r.id,r.tool_call_id,r.intent_id,r.evidence_key)))) "
    "ORDER BY r.decided_ms,r.id LIMIT ?"
)


@dataclass(frozen=True)
class ActionBinding:
    owner_id: str
    native_launch_key: str | None
    prompt_id: str
    tool_call_id: str
    intent_id: str
    task_revision: int
    manifest_sha256: str | None

    @classmethod
    def from_call(cls, db, call):
        digest = call["action_sha256"]
        if digest is None:
            arguments = _payload(db, call["arguments_body"])
            if arguments is not None:
                digest = action_digest(call["tool_name"], json.loads(arguments))
        return cls(
            call["owner_id"],
            call["native_launch_key"],
            call["prompt_id"],
            call["id"],
            call["action_intent_id"],
            call["action_revision"] or call["revision"],
            digest,
        )


@dataclass(frozen=True)
class NativeActionStop:
    """A persistent Go status with the action binding supplied by its trusted reader."""

    binding: ActionBinding
    lease_epoch: int
    status: dict


def action_digest(tool_name, arguments):
    return hashlib.sha256(encoded({"tool": tool_name, "arguments": arguments}).encode()).hexdigest()


def _payload(db, content):
    resolver = getattr(db, "native_payloads", None)
    if resolver:
        try:
            return resolver.resolve(content)
        except DomainError as error:
            if error.code != "NATIVE_PAYLOAD_UNAVAILABLE":
                raise
            return None
    return content


def _uncertain_marker(value):
    if not isinstance(value, str):
        return False
    marker = value.strip().upper().replace("-", "_").replace(" ", "_")
    return (
        "TIMEOUT" in marker
        or "TIMED_OUT" in marker
        or marker
        in {
            "UNKNOWN",
            "PENDING",
            "ACCEPTED",
            "SUBMITTED",
            "NOT_FOUND",
            "NOT_STARTED",
            "NOT_SUBMITTED",
        }
        or marker.endswith(("_OUTCOME_UNKNOWN", "_NOT_FOUND"))
    )


def _uncertain_result_fields(value):
    if not isinstance(value, dict):
        return _uncertain_marker(value)
    return (
        value.get("outcomeKnown") is False
        or value.get("timedOut") is True
        or value.get("timeout") is True
        or value.get("found") is False
        or any(
            _uncertain_marker(value.get(key))
            for key in ("state", "status", "outcome", "error", "errorCode")
        )
    )


def uncertain_tool_result(value):
    return _uncertain_result_fields(value) or (
        isinstance(value, dict) and _uncertain_result_fields(value.get("structuredContent"))
    )


def _result_failed(value):
    return isinstance(value, dict) and (
        value.get("error")
        or value.get("errorCode")
        or value.get("isError") is True
        or value.get("is_error") is True
        or value.get("success") is False
        or value.get("ok") is False
        or value.get("executionStarted") is False
        or value.get("exitCode", 0) != 0
        or any(
            isinstance(value.get(key), str)
            and value[key].lower() in {"failed", "error", "cancelled", "canceled", "rejected"}
            for key in ("state", "status", "outcome")
        )
    )


def _successful_result(db, call):
    if call["state"] != "succeeded" or not call["result_body"]:
        return False
    try:
        body = json.loads(_payload(db, call["result_body"]))
        if not isinstance(body, dict) or not isinstance(body.get("tool_call_id"), str):
            return False
        if call["idempotency_key"] != call["turn_id"] + ":" + body["tool_call_id"]:
            return False
        result = json.loads(body["text"])
    except (ValueError, TypeError, KeyError):
        return False
    return not (
        result is None
        or result is False
        or uncertain_tool_result(result)
        or _result_failed(result)
        or isinstance(result, dict)
        and _result_failed(result.get("structuredContent"))
    )


def _record(db, call, outcome, evidence_key, *, force_unknown=False):
    binding = ActionBinding.from_call(db, call)
    if not binding.manifest_sha256:
        outcome = NEEDS_HUMAN
    epoch = call["lease_epoch"] or call["turn_epoch"]
    previous = row(
        db,
        "SELECT * FROM tool_call_reconciliations WHERE tool_call_id=? AND lease_epoch=?",
        (binding.tool_call_id, epoch),
    )
    if previous:
        if (
            any(previous[key] != value for key, value in vars(binding).items())
            or previous["outcome"] != NEEDS_HUMAN
            and outcome not in (NEEDS_HUMAN, previous["outcome"])
            or previous["outcome"] == NOT_SUBMITTED
            and call["result_message_id"] is not None
        ):
            outcome, evidence_key, force_unknown = NEEDS_HUMAN, CONFLICT, True
        if previous["evidence_key"] in {CONFLICT, PROMPT_MISMATCH} or (
            not force_unknown and (outcome == NEEDS_HUMAN or outcome == previous["outcome"])
        ):
            return previous
        db.execute(
            "UPDATE tool_call_reconciliations SET outcome=?,evidence_key=?,decided_ms=?,"
            "result_message_id=COALESCE(?,result_message_id) WHERE id=?",
            (outcome, evidence_key, now_ms(), call["result_message_id"], previous["id"]),
        )
        ident = previous["id"]
    else:
        ident = identity()
        db.execute(
            "INSERT INTO tool_call_reconciliations "
            "(id,tool_call_id,turn_id,lease_epoch,owner_id,native_launch_key,prompt_id,intent_id,"
            "task_revision,manifest_sha256,outcome,evidence_key,decided_ms,result_message_id) "
            "VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
            (
                ident,
                binding.tool_call_id,
                call["turn_id"],
                epoch,
                binding.owner_id,
                binding.native_launch_key,
                binding.prompt_id,
                binding.intent_id,
                binding.task_revision,
                binding.manifest_sha256,
                outcome,
                evidence_key,
                now_ms(),
                call["result_message_id"],
            ),
        )
    return row(db, "SELECT * FROM tool_call_reconciliations WHERE id=?", (ident,))


def _reconcile_result(db, call, evidence_key, *, prompt_mismatch=False):
    if prompt_mismatch:
        return _record(db, call, NEEDS_HUMAN, PROMPT_MISMATCH, force_unknown=True)
    if _successful_result(db, call):
        return _record(db, call, DONE, "tool-result:" + call["result_message_id"])
    return _record(db, call, NEEDS_HUMAN, evidence_key)


def turn_has_reconciliation_evidence(db, turn_id):
    return (
        row(
            db,
            "SELECT 1 FROM turns t WHERE t.id=? AND ("
            "EXISTS (SELECT 1 FROM tool_call_reconciliations r WHERE r.turn_id=t.id) "
            "OR EXISTS (SELECT 1 FROM runtime_history h WHERE h.source='tool_call_reconciliations' "
            "AND json_extract(h.record_json,'$.turn_id')=t.id))",
            (turn_id,),
        )
        is not None
    )


def has_unresolved_actions(db, conversation_id):
    return (
        row(
            db,
            "SELECT 1 FROM tool_call_reconciliations r JOIN turns t ON t.id=r.turn_id "
            "JOIN conversations c ON c.id=t.conversation_id AND c.owner_id=r.owner_id "
            "WHERE t.conversation_id=? AND r.outcome='needs_human' LIMIT 1",
            (conversation_id,),
        )
        is not None
    )


def has_unresolved_launch_or_turn(db, owner, launch_id, turn_id):
    return bool(
        row(
            db,
            "SELECT 1 FROM tool_call_reconciliations WHERE owner_id=? AND outcome='needs_human' "
            "AND disposition IS NULL AND (native_launch_key=? OR turn_id=?) LIMIT 1",
            (owner, launch_id, turn_id),
        )
    )


def unresolved_action_count(db, owner, conversations):
    return db.execute(
        "SELECT count(*) FROM tool_call_reconciliations r JOIN turns t ON t.id=r.turn_id "
        "JOIN conversations c ON c.id=t.conversation_id AND c.owner_id=r.owner_id "
        "WHERE t.conversation_id IN (SELECT value FROM json_each(?)) "
        "AND r.owner_id=? AND r.outcome='needs_human'",
        (encoded(conversations), owner),
    ).fetchone()[0]


def for_approval(db, owner, intent, revision, digest):
    return rows(
        db,
        "SELECT * FROM tool_call_reconciliations WHERE owner_id=? AND intent_id=? "
        "AND task_revision=? AND manifest_sha256=?",
        (owner, intent, revision, digest),
    )


def reconcile_turn(db, turn_id, lease_epoch, *, stop_event_id, native_error=None):
    calls = rows(
        db,
        _CALLS + "t.id=? AND t.lease_epoch=? AND x.lease_epoch IN (0,?)",
        (turn_id, lease_epoch, lease_epoch),
    )
    for call in calls:
        _reconcile_result(
            db,
            call,
            f"turn-watchdog-stop:{stop_event_id}",
            prompt_mismatch=native_error == PROMPT_MISMATCH,
        )


def reconcile_tool(db, tool_id, *, uncertain=False):
    if not uncertain and not row(
        db, "SELECT 1 FROM tool_call_reconciliations WHERE tool_call_id=?", (tool_id,)
    ):
        return None
    call = row(
        db,
        _CALLS + "x.id=? AND x.lease_epoch IN (0,t.lease_epoch)",
        (tool_id,),
    )
    if call:
        source = (
            "tool-result:" + call["result_message_id"]
            if call["result_message_id"]
            else "tool-call:" + tool_id
        )
        return _reconcile_result(db, call, source)
    return None


def recover_unsettled_actions(db, conversation_ids=None):
    for call in rows(
        db,
        _CALLS + "x.state='unknown' AND x.lease_epoch IN (0,t.lease_epoch) "
        "AND (? IS NULL OR t.conversation_id IN (SELECT value FROM json_each(?))) "
        "AND NOT EXISTS(SELECT 1 FROM tool_call_reconciliations r WHERE r.tool_call_id=x.id "
        "AND r.lease_epoch=COALESCE(NULLIF(x.lease_epoch,0),t.lease_epoch))",
        (conversation_ids, conversation_ids),
    ):
        _reconcile_result(db, call, "tool-call:" + call["id"])


def reconcile_native_action_stop(db, evidence: NativeActionStop):
    """Consume a host-verified persistent status for a launch bound to one action."""
    binding, status = evidence.binding, evidence.status
    if not binding.native_launch_key:
        return None
    call = row(
        db,
        _CALLS + "x.id=? AND x.lease_epoch=? AND t.lease_epoch=x.lease_epoch",
        (binding.tool_call_id, evidence.lease_epoch),
    )
    if not call or not binding.manifest_sha256 or binding != ActionBinding.from_call(db, call):
        return None
    if status.get("observationErrorCode") == PROMPT_MISMATCH:
        return _reconcile_result(db, call, PROMPT_MISMATCH, prompt_mismatch=True)
    result = status.get("result")
    if (
        isinstance(result, dict)
        and status.get("state") in {"failed", "cancelled"}
        and result.get("state") == status["state"]
        and result.get("inputStopped") is True
        and result.get("outcomeKnown") is True
        and result.get("executionStarted") is False
        and type(result.get("finishedMs")) is int
        and result["finishedMs"] > 0
    ):
        if _successful_result(db, call):
            return _record(db, call, NEEDS_HUMAN, CONFLICT, force_unknown=True)
        if not call["result_message_id"] and call["state"] in {"unknown", "cancelled"}:
            return _record(
                db,
                call,
                NOT_SUBMITTED,
                f"native-action-stop:{binding.native_launch_key}:{result['finishedMs']}",
            )
    return _reconcile_result(db, call, "tool-call:" + call["id"])


def record_disposition(db, owner, reconciliation_id, *, actor, disposition, reason):
    if (
        disposition not in ("retry", "abandon")
        or not isinstance(actor, str)
        or not actor.strip()
        or not isinstance(reason, str)
        or not reason.strip()
    ):
        raise DomainError("INVALID_ACTION_DISPOSITION")
    changed = db.execute(
        "UPDATE tool_call_reconciliations SET disposition=?,disposed_by=?,disposition_reason=?,disposed_ms=? "
        "WHERE id=? AND owner_id=? AND outcome='needs_human' AND disposition IS NULL",
        (disposition, actor, reason, now_ms(), reconciliation_id, owner),
    )
    recorded = row(
        db,
        "SELECT * FROM tool_call_reconciliations WHERE id=? AND owner_id=?",
        (reconciliation_id, owner),
    )
    if changed.rowcount or (
        recorded
        and (recorded["disposition"], recorded["disposed_by"], recorded["disposition_reason"])
        == (disposition, actor, reason)
    ):
        return recorded
    raise DomainError("ACTION_DISPOSITION_CONFLICT", 409)
