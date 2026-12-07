"""Host authorization and execution claims for frozen external actions."""

import json

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage import external_action_reconciliation as actions
from roami_agent.storage.action_approval import ActionApprovalLedger
from roami_agent.storage.database import row, rows

WAITING = "waiting_approval"
SLA_MS = 60 * 60 * 1000


def _event(db, intent, version, kind, *, decision=None, receipt=None, actor="host", detail=None):
    db.execute(
        "INSERT INTO approval_gate_events(intent_id,base_version_id,decision_id,receipt_id,"
        "actor,kind,detail_json,at_ms) VALUES(?,?,?,?,?,?,?,?)",
        (
            intent,
            version,
            decision,
            receipt,
            actor,
            kind,
            encoded(detail) if detail else None,
            now_ms(),
        ),
    )


def audit_denial(db, sid, intent_id):
    known = row(db, "SELECT 1 FROM action_intents WHERE id=? AND swarm_id=?", (intent_id, sid))
    if known and not row(
        db,
        "SELECT 1 FROM approval_gate_events WHERE intent_id=? AND kind='superseded' "
        "AND json_extract(detail_json,'$.code')='SWARM_HOST_CREDENTIAL_REQUIRED'",
        (intent_id,),
    ):
        _event(db, intent_id, None, "superseded", detail={"code": "SWARM_HOST_CREDENTIAL_REQUIRED"})


def _owned(db, owner, sid, intent_id):
    intent = ActionApprovalLedger.owned_intent(db, owner, intent_id)
    if not intent or intent["swarm_id"] != sid:
        raise DomainError("ACTION_INTENT_NOT_FOUND", 404)
    return intent


def _claim(db, intent, version):
    return row(
        db,
        "SELECT * FROM approval_gate_claims WHERE intent_id=? AND base_version_id=?",
        (intent, version),
    )


def _decision(db, intent, version):
    return row(
        db,
        "SELECT * FROM approval_gate_decisions WHERE intent_id=? AND base_version_id=?",
        (intent, version),
    )


def _view(intent, version, state, decision=None):
    return {
        "intentId": intent["id"],
        "baseVersionId": version["id"],
        "taskRevision": version["author_revision"],
        "manifestSha256": version["manifest_sha256"],
        "actionKind": intent["action_kind"],
        "memberId": intent["member_id"],
        "taskId": version["author_task_id"],
        "manifest": json.loads(version["manifest_json"]),
        "pauseScope": json.loads(intent["pause_scope_json"]),
        "state": state,
        **({"decisionId": decision["id"], "reason": decision["reason"]} if decision else {}),
    }


def _current_work(db, intent, version):
    return row(
        db,
        "SELECT w.id,w.task_id FROM swarm_members m JOIN swarm_work_items w ON w.id=m.current_work_id "
        "JOIN tasks t ON t.id=w.task_id JOIN swarm_groups g ON g.id=w.swarm_id "
        "JOIN swarm_goal_delegations d ON d.id=? AND d.swarm_id=g.id "
        "WHERE m.id=? AND m.swarm_id=g.id AND m.retired_ms IS NULL AND g.id=? AND g.archived=0 "
        "AND d.revoked_ms IS NULL AND m.id IN (SELECT value FROM json_each(d.member_ids_json)) "
        "AND t.id=? AND t.owner_id=? AND t.origin_conversation_id=g.conversation_id AND t.revision=? "
        "AND (SELECT a.id FROM task_attempts a WHERE a.task_id=t.id AND a.task_revision=t.revision "
        "ORDER BY a.attempt_no DESC LIMIT 1)=?",
        (
            intent["delegation_id"],
            intent["member_id"],
            intent["swarm_id"],
            version["author_task_id"],
            intent["owner_id"],
            version["author_revision"],
            version["author_run_id"],
        ),
    )


def _resume_target_current(db, intent, version):
    latest = ActionApprovalLedger.latest(db, intent["id"])
    if not latest or latest["id"] != version["id"]:
        return False
    work = _current_work(db, intent, version)
    return bool(work and work["id"] == json.loads(intent["pause_scope_json"])["workId"])


def request(db, owner, sid, version):
    intent = _owned(db, owner, sid, version["item_id"])
    work = _current_work(db, intent, version)
    if not work or ActionApprovalLedger.latest(db, intent["id"])["id"] != version["id"]:
        raise DomainError("ACTION_VERSION_SUPERSEDED", 409)
    if _handoff(db, intent):
        raise DomainError("ACTION_HANDOFF_ALREADY_RECORDED", 409)
    if intent["pause_scope_json"]:
        scope = json.loads(intent["pause_scope_json"])
        if scope["baseVersionId"] == version["id"]:
            return _view(intent, version, _state(db, intent, version))
        previous = _decision(db, intent["id"], scope["baseVersionId"])
        if previous and previous["decision"] == "approved":
            raise DomainError("APPROVAL_GATE_ALREADY_AUTHORIZED", 409)
        _event(db, intent["id"], scope["baseVersionId"], "superseded", actor="agent")
    scope = {
        "baseVersionId": version["id"],
        "delegationId": intent["delegation_id"],
        "workId": work["id"],
        "requestedMs": now_ms(),
    }
    db.execute(
        "UPDATE action_intents SET pause_scope_json=?,resume_run_id=NULL WHERE id=?",
        (encoded(scope), intent["id"]),
    )
    _event(db, intent["id"], version["id"], "paused", actor="agent")
    return _view({**intent, "pause_scope_json": encoded(scope)}, version, WAITING)


def _prepare(db, intent, version):
    stamp = now_ms()
    db.execute(
        "INSERT INTO approval_gate_claims(intent_id,base_version_id,claim_state,created_ms,updated_ms) "
        "VALUES(?,?,'prepared',?,?) ON CONFLICT(intent_id,base_version_id) DO NOTHING",
        (intent, version, stamp, stamp),
    )


def decide(
    db,
    owner,
    sid,
    intent_id,
    *,
    base_version_id,
    decision,
    task_revision,
    manifest_sha256,
    idempotency_key,
    authority_evidence,
    reason=None,
):
    """Return conflicts to the caller after the audit write commits."""
    if (
        decision not in {"approved", "rejected"}
        or not isinstance(authority_evidence, str)
        or not authority_evidence.strip()
        or not isinstance(idempotency_key, str)
        or not idempotency_key.strip()
        or type(task_revision) is not int
    ):
        raise DomainError("INVALID_APPROVAL_GATE_DECISION")
    actor = "human:" + owner
    saved = row(
        db, "SELECT * FROM approval_gate_decisions WHERE idempotency_key=?", (idempotency_key,)
    )
    if saved is None:
        cold = row(
            db,
            "SELECT record_json FROM runtime_history WHERE source='approval_gate_decisions' "
            "AND json_extract(record_json,'$.idempotency_key')=?",
            (idempotency_key,),
        )
        saved = json.loads(cold["record_json"]) if cold else None
    intent = _owned(db, owner, sid, intent_id)
    if saved and (
        saved["actor_owner"],
        saved["intent_id"],
        saved["base_version_id"],
        saved["decision"],
    ) == (
        owner,
        intent_id,
        base_version_id,
        decision,
    ):
        return saved, None
    latest = ActionApprovalLedger.latest(db, intent_id)
    scope = json.loads(intent["pause_scope_json"] or "{}")
    existing = _decision(db, intent_id, base_version_id)
    if saved:
        code = "APPROVAL_GATE_IDEMPOTENCY_CONFLICT"
    elif (
        not latest
        or (latest["id"], latest["author_revision"], latest["manifest_sha256"])
        != (base_version_id, task_revision, manifest_sha256)
        or not _current_work(db, intent, latest)
    ):
        code = "ACTION_VERSION_SUPERSEDED"
    elif existing and existing["decision"] == decision:
        return existing, None
    elif existing or scope.get("baseVersionId") != base_version_id:
        code = "APPROVAL_GATE_SUPERSEDED"
    else:
        code = None
    if code:
        _event(
            db,
            intent_id,
            base_version_id,
            "superseded",
            actor=actor,
            decision=existing["id"] if existing else None,
            detail={"code": code},
        )
        return None, code
    decision_id = identity()
    db.execute(
        "INSERT INTO approval_gate_decisions(id,intent_id,base_version_id,decision,actor_owner,"
        "authority_evidence,reason,idempotency_key,task_revision,manifest_sha256,decided_ms) "
        "VALUES(?,?,?,?,?,?,?,?,?,?,?)",
        (
            decision_id,
            intent_id,
            base_version_id,
            decision,
            owner,
            authority_evidence,
            reason,
            idempotency_key,
            task_revision,
            manifest_sha256,
            now_ms(),
        ),
    )
    _event(db, intent_id, base_version_id, decision, decision=decision_id, actor=actor)
    # Earlier handoffs and evidence take precedence over a new claim.
    if (
        decision == "approved"
        and not _handoff(db, intent)
        and not _evidence(db, intent, latest)
        and not intent["resume_run_id"]
    ):
        _prepare(db, intent_id, base_version_id)
    return _decision(db, intent_id, base_version_id), None


def _handoff(db, intent):
    return ActionApprovalLedger.receipt(
        db,
        intent["owner_id"],
        (intent["scope_kind"], intent["scope_id"]),
        "action-handoff:" + intent["id"],
    )


def _evidence(db, intent, version):
    return actions.for_approval(
        db, intent["owner_id"], intent["id"], version["author_revision"], version["manifest_sha256"]
    )


def _native_run_recorded(db, intent, *, include_turn):
    run_id = intent["resume_run_id"]
    if not run_id:
        return False
    return (
        row(
            db,
            "SELECT 1 FROM turns u JOIN swarm_groups g ON g.conversation_id=u.conversation_id "
            "WHERE ? AND u.id=? AND g.id=? AND (u.lease_epoch>0 OR u.state IN ('running','completed') "
            "OR EXISTS(SELECT 1 FROM events e WHERE e.turn_id=u.id AND e.conversation_id=u.conversation_id "
            "AND e.kind='turn.native_delivery')) "
            "UNION ALL SELECT 1 FROM task_attempts a JOIN tasks t ON t.id=a.task_id "
            "JOIN swarm_groups g ON g.conversation_id=t.origin_conversation_id "
            "WHERE a.id=? AND g.id=? AND t.owner_id=? "
            "UNION ALL SELECT 1 FROM events e JOIN task_attempts a ON a.id=json_extract(e.payload_json,'$.runId') "
            "AND a.task_id=e.task_id JOIN tasks t ON t.id=a.task_id "
            "JOIN swarm_groups g ON g.conversation_id=t.origin_conversation_id "
            "WHERE e.turn_id=? AND json_extract(e.payload_json,'$.nativeTurnId')=e.turn_id "
            "AND e.kind IN ('task.started','task.preparing') AND g.id=? AND t.owner_id=? LIMIT 1",
            (
                include_turn,
                run_id,
                intent["swarm_id"],
                run_id,
                intent["swarm_id"],
                intent["owner_id"],
                run_id,
                intent["swarm_id"],
                intent["owner_id"],
            ),
        )
        is not None
    )


def _state(db, intent, version, decision=None):
    intent_id, version_id = intent["id"], version["id"]
    decision = decision or _decision(db, intent_id, version_id)
    if decision is None:
        return actions.NEEDS_HUMAN if _handoff(db, intent) else WAITING
    if decision["decision"] == "rejected":
        return "rejected"
    if (decision["task_revision"], decision["manifest_sha256"]) != (
        version["author_revision"],
        version["manifest_sha256"],
    ):
        return actions.NEEDS_HUMAN
    claim = _claim(db, intent_id, version_id)
    if claim and claim["claim_state"] == "settled":
        return "settled"
    evidence = _evidence(db, intent, version)
    outcomes = {item["outcome"] for item in evidence}
    if outcomes == {actions.DONE}:
        return actions.DONE
    if not claim:
        if (
            outcomes == {actions.NOT_SUBMITTED}
            and not _handoff(db, intent)
            and not _native_run_recorded(db, intent, include_turn=True)
            and _resume_target_current(db, intent, version)
        ):
            return "prepared"
        return actions.NEEDS_HUMAN
    if claim["claim_state"] == "submitted":
        if outcomes == {actions.NOT_SUBMITTED}:
            return actions.NOT_SUBMITTED
        call = row(
            db,
            "SELECT x.state,t.state AS turn_state FROM tool_calls x JOIN turns t ON t.id=x.turn_id "
            "WHERE x.id=? AND t.id=?",
            (claim["submission_evidence_key"], claim["run_id"]),
        )
        if not outcomes and call and call["state"] == "running" and call["turn_state"] == "running":
            return "submitted"
        return actions.NEEDS_HUMAN
    if (
        not outcomes.difference({actions.NOT_SUBMITTED})
        and not _handoff(db, intent)
        # The continuation must enter Main before it can consume a prepared claim.
        and not _native_run_recorded(db, intent, include_turn=False)
        and _resume_target_current(db, intent, version)
    ):
        return "prepared"
    return actions.NEEDS_HUMAN


def _intents(db, sid=None, delegation=None, work=None, *, include_revoked=False):
    return rows(
        db,
        "SELECT i.* FROM action_intents i JOIN swarm_groups g ON g.id=i.swarm_id AND g.archived=0 "
        "JOIN swarm_goal_delegations d ON d.id=i.delegation_id "
        "JOIN conversations c ON c.id=g.conversation_id AND c.deleted_ms IS NULL "
        "WHERE i.pause_scope_json IS NOT NULL AND (? IS NULL OR i.swarm_id=?) "
        "AND (? IS NULL OR i.delegation_id=?) "
        "AND (? IS NULL OR json_extract(i.pause_scope_json,'$.workId')=?) "
        "AND (d.revoked_ms IS NULL OR (? AND EXISTS(SELECT 1 FROM approval_gate_decisions a "
        "WHERE a.intent_id=i.id AND a.base_version_id=json_extract(i.pause_scope_json,'$.baseVersionId') "
        "AND a.decision='approved'))) "
        "AND NOT EXISTS(SELECT 1 FROM approval_gate_decisions a WHERE a.intent_id=i.id "
        "AND a.base_version_id=json_extract(i.pause_scope_json,'$.baseVersionId') AND a.decision='rejected') "
        "AND NOT EXISTS(SELECT 1 FROM approval_gate_claims a WHERE a.intent_id=i.id "
        "AND a.base_version_id=json_extract(i.pause_scope_json,'$.baseVersionId') AND a.claim_state='settled') "
        "ORDER BY i.created_ms,i.id",
        (sid, sid, delegation, delegation, work, work, include_revoked),
    )


def _gated_version(db, intent):
    scope = json.loads(intent["pause_scope_json"])
    return ActionApprovalLedger.version(db, intent["owner_id"], scope["baseVersionId"])


def pending_cards(db, owner, sid, *, diagnostics=False):
    cards = [
        _view(intent, version, state, _decision(db, intent["id"], version["id"]))
        for intent in _intents(db, sid, include_revoked=True)
        if intent["owner_id"] == owner
        and (version := _gated_version(db, intent))
        and (state := _state(db, intent, version)) in {WAITING, actions.NEEDS_HUMAN}
    ]
    if diagnostics:
        stamp = now_ms()
        for card in cards:
            due = card["pauseScope"]["requestedMs"] + SLA_MS
            notice = row(
                db,
                "SELECT json_extract(detail_json,'$.noticeCode') AS code,at_ms FROM approval_gate_events "
                "WHERE intent_id=? AND base_version_id=? AND kind='sla_escalated' "
                "ORDER BY id DESC LIMIT 1",
                (card["intentId"], card["baseVersionId"]),
            )
            work = row(
                db,
                "SELECT title FROM swarm_work_items WHERE id=? AND swarm_id=?",
                (card["pauseScope"]["workId"], sid),
            )
            card.update(
                summary=work["title"] if work else card["actionKind"],
                requestedAtMs=card["pauseScope"]["requestedMs"],
                sla={
                    "dueAtMs": due,
                    "overdue": stamp >= due,
                    "escalatedAtMs": notice["at_ms"] if notice else None,
                    "noticeCode": notice["code"] if notice else None,
                },
            )
    return cards


def waiting(db, sid, delegation):
    return any(
        _state(db, intent, version) in {WAITING, actions.NEEDS_HUMAN}
        for intent in _intents(db, sid, delegation)
        if (version := _gated_version(db, intent))
    )


def work_paused(db, sid, work):
    return any(
        _state(db, intent, version) in {WAITING, "prepared", "submitted", actions.NEEDS_HUMAN}
        for intent in _intents(db, sid, work=work)
        if (version := _gated_version(db, intent))
    )


def task_paused(db, task_id):
    return any(
        work_paused(db, work["swarm_id"], work["id"])
        for work in rows(
            db,
            "WITH RECURSIVE ancestors(id,parent_task_id) AS (SELECT id,parent_task_id FROM tasks "
            "WHERE id=? UNION SELECT t.id,t.parent_task_id FROM tasks t JOIN ancestors a ON t.id=a.parent_task_id) "
            "SELECT w.id,w.swarm_id FROM swarm_work_items w JOIN ancestors a ON a.id=w.task_id "
            "WHERE EXISTS (SELECT 1 FROM action_intents i WHERE i.swarm_id=w.swarm_id "
            "AND i.pause_scope_json IS NOT NULL AND json_extract(i.pause_scope_json,'$.workId')=w.id)",
            (task_id,),
        )
    )


def resumable(db, owner, sid, intent_id, version_id):
    intent = _owned(db, owner, sid, intent_id)
    version = _gated_version(db, intent) if intent["pause_scope_json"] else None
    if not version or version_id != version["id"] or _state(db, intent, version) != "prepared":
        return None
    return intent, version


def bind_resume(db, intent, version, turn_id):
    _prepare(db, intent["id"], version["id"])
    db.execute("UPDATE action_intents SET resume_run_id=? WHERE id=?", (turn_id, intent["id"]))
    decision = _decision(db, intent["id"], version["id"])
    _event(
        db,
        intent["id"],
        version["id"],
        "resumed",
        decision=decision["id"],
        detail={"runId": turn_id},
    )


def submit(db, owner, sid, intent_id, version_id, *, turn_id, tool_call_id):
    from roami_agent.storage.swarm_work_pause import active_pause

    target = resumable(db, owner, sid, intent_id, version_id)
    if not target or target[0]["resume_run_id"] != turn_id:
        raise DomainError("APPROVAL_GATE_SUBMISSION_BLOCKED", 409)
    intent, version = target
    if active_pause(db, sid) or row(
        db,
        "SELECT 1 FROM swarm_groups WHERE id=? AND paused=1 "
        "UNION ALL SELECT 1 FROM swarm_goal_pulse WHERE id=? AND breaker_opened_ms IS NOT NULL",
        (sid, intent["delegation_id"]),
    ):
        raise DomainError("APPROVAL_GATE_SUBMISSION_BLOCKED", 409)
    if not row(
        db,
        "SELECT 1 FROM workspace_reservations w JOIN jobs j ON j.aggregate_id=w.holder_id "
        "AND j.kind='turn.run' AND w.holder_kind=j.kind "
        "AND w.fence_token=j.lease_owner||':'||j.id||':'||j.lease_epoch "
        "WHERE j.aggregate_id=? AND w.lease_until_ms>? AND j.lease_until_ms>? "
        "AND json_extract(j.payload_json,'$.approvalResume.intentId')=? "
        "AND json_extract(j.payload_json,'$.approvalResume.baseVersionId')=?",
        (turn_id, now_ms(), now_ms(), intent_id, version_id),
    ):
        raise DomainError("SWARM_WORKSPACE_RESERVED", 409)
    call = row(
        db,
        "SELECT id FROM tool_calls WHERE id=? AND turn_id=? AND state='running' "
        "AND tool_name='swarm_action_approval' AND effect='write'",
        (tool_call_id, turn_id),
    )
    if (
        not call
        or not db.execute(
            "UPDATE approval_gate_claims SET claim_state='submitted',submission_evidence_key=?,"
            "run_id=?,updated_ms=? WHERE intent_id=? AND base_version_id=? AND claim_state='prepared'",
            (tool_call_id, turn_id, now_ms(), intent_id, version_id),
        ).rowcount
    ):
        raise DomainError("APPROVAL_GATE_SUBMISSION_BLOCKED", 409)
    db.execute(
        "UPDATE tool_calls SET action_revision=?,action_sha256=? WHERE id=?",
        (version["author_revision"], version["manifest_sha256"], tool_call_id),
    )
    return "approval:" + intent["id"] + ":" + version_id


def reconcile_submission(db, tool_call_id):
    claim = row(
        db,
        "SELECT * FROM approval_gate_claims WHERE submission_evidence_key=? AND claim_state='submitted'",
        (tool_call_id,),
    )
    if not claim:
        return None
    evidence = actions.reconcile_tool(db, tool_call_id, uncertain=True)
    decision = _decision(db, claim["intent_id"], claim["base_version_id"])
    if (
        evidence
        and evidence["outcome"] == actions.DONE
        and evidence["result_message_id"]
        and db.execute(
            "UPDATE approval_gate_claims SET claim_state='settled',updated_ms=? WHERE intent_id=? "
            "AND base_version_id=? AND claim_state='submitted' AND submission_evidence_key=? AND run_id=?",
            (
                now_ms(),
                claim["intent_id"],
                claim["base_version_id"],
                tool_call_id,
                evidence["turn_id"],
            ),
        ).rowcount
    ):
        _event(
            db,
            claim["intent_id"],
            claim["base_version_id"],
            "resumed",
            decision=decision["id"],
            receipt=evidence["result_message_id"],
            detail={"state": "settled"},
        )
    return evidence


def scan(db, stamp, notify):
    """Recover failed submissions and raise each waiting version's SLA once."""
    for claim in rows(
        db,
        "SELECT c.submission_evidence_key FROM approval_gate_claims c "
        "JOIN tool_calls x ON x.id=c.submission_evidence_key JOIN turns t ON t.id=x.turn_id "
        "WHERE c.claim_state='submitted' AND (x.state!='running' OR t.state!='running') "
        "AND NOT EXISTS(SELECT 1 FROM tool_call_reconciliations r WHERE r.tool_call_id=x.id "
        "AND r.lease_epoch=COALESCE(NULLIF(x.lease_epoch,0),t.lease_epoch) "
        "AND r.outcome!='confirmed_done')",
    ):
        reconcile_submission(db, claim["submission_evidence_key"])
    ready, escalated = [], set()
    for intent in _intents(db, include_revoked=True):
        version = _gated_version(db, intent)
        if not version:
            continue
        intent_id, version_id = intent["id"], version["id"]
        decision = _decision(db, intent_id, version_id)
        state = _state(db, intent, version, decision)
        if state == "prepared":
            ready.append((intent, version))
        if state not in {WAITING, actions.NEEDS_HUMAN}:
            continue
        scope = json.loads(intent["pause_scope_json"])
        if state == WAITING and stamp < scope["requestedMs"] + SLA_MS:
            continue
        code = "ACTION_APPROVAL_SLA" if state == WAITING else "ACTION_APPROVAL_NEEDS_HUMAN"
        if row(
            db,
            "SELECT 1 FROM approval_gate_events WHERE intent_id=? AND base_version_id=? "
            "AND kind='sla_escalated' AND json_extract(detail_json,'$.noticeCode')=?",
            (intent_id, version_id, code),
        ):
            continue
        team = row(db, "SELECT conversation_id FROM swarm_groups WHERE id=?", (intent["swarm_id"],))
        notice = notify(db, intent, team, version_id, code)
        _event(
            db,
            intent_id,
            version_id,
            "sla_escalated",
            decision=decision["id"] if decision else None,
            detail={"noticeCode": code, "eventId": notice},
        )
        escalated.add((intent["owner_id"], intent["swarm_id"]))
    return ready, escalated
