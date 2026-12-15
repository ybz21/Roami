"""Change the current roster without discarding a member's execution history."""

import json

from roami_agent.dispatch.swarm_member_stop import require_stopped_member_task
from roami_agent.dispatch.task_cancellation import request_task_cancellation
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import event, row, rows
from roami_agent.storage.swarm_goal_pulse import configure as configure_pulse
from roami_agent.storage.swarm_member_health import reset_after_restore
from roami_agent.storage.swarm_repository import changed, enqueue, group, receipt
from roami_agent.storage.task_session_closures import session_closure

_STABLE_TASK_STATES = {"succeeded", "failed", "cancelled", "interrupted", "waiting_user"}


def schedule_task_session_close(db, owner, task_id):
    """Cancel active execution and enqueue session closure so no zombie session remains."""
    task = row(db, "SELECT * FROM tasks WHERE id=? AND owner_id=?", (task_id, owner))
    if not task:
        return False
    tree = (
        "WITH RECURSIVE tree(id) AS ("
        "SELECT ? UNION SELECT t.id FROM tasks t JOIN tree ON t.parent_task_id=tree.id) "
    )
    for job in rows(
        db,
        tree + "SELECT * FROM jobs WHERE aggregate_id IN (SELECT id FROM tree) "
        "AND kind='task.steer' AND state='queued'",
        (task_id,),
    ):
        payload = json.loads(job["payload_json"])
        payload["status"] = "cancelled"
        db.execute(
            "UPDATE jobs SET state='done',payload_json=? WHERE id=?",
            (encoded(payload), job["id"]),
        )
    if row(
        db,
        tree + "SELECT id FROM tasks WHERE id IN (SELECT id FROM tree) "
        "AND state NOT IN ('succeeded','failed','cancelled','interrupted','waiting_user') LIMIT 1",
        (task_id,),
    ):
        request_task_cancellation(db, owner, task_id)
    run = row(
        db,
        "SELECT * FROM task_attempts WHERE task_id=? ORDER BY attempt_no DESC LIMIT 1",
        (task_id,),
    )
    if not run:
        return False
    prior = session_closure(db, task_id)
    if prior and prior["state"] in {"closing", "closed"}:
        return False
    native = row(db, "SELECT id FROM native_sessions WHERE task_id=?", (task_id,))
    session_id = native["id"] if run["executor_kind"] == "native" and native else run["session_id"]
    if not session_id:
        return False
    stamp = now_ms()
    db.execute(
        "INSERT INTO task_session_closures(task_id,task_revision,run_id,launch_id,session_id,state,updated_ms) "
        "VALUES(?,?,?,?,?,'closing',?) ON CONFLICT(task_id) DO UPDATE SET "
        "task_revision=excluded.task_revision,run_id=excluded.run_id,launch_id=excluded.launch_id,"
        "session_id=excluded.session_id,state='closing',error_code=NULL,updated_ms=excluded.updated_ms",
        (task_id, task["revision"], run["id"], run["launch_id"], session_id, stamp),
    )
    db.execute(
        "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
        "VALUES(?,'task.close_session',?,?,?,'queued',?) ON CONFLICT(dedupe_key) DO UPDATE SET "
        "state='queued',payload_json=excluded.payload_json,available_ms=excluded.available_ms",
        (
            identity(),
            task_id,
            "close-session:" + task_id,
            encoded({"owner": owner, "revision": task["revision"], "runId": run["id"]}),
            stamp,
        ),
    )
    event(
        db,
        task["origin_conversation_id"],
        "task.session_closing",
        {"taskId": task_id},
        task_id=task_id,
    )
    return True


def _stop_member_sessions(db, owner, member_id):
    stopped = False
    for task in rows(
        db,
        "SELECT DISTINCT t.id FROM tasks t WHERE t.id IN ("
        "SELECT w.task_id FROM swarm_member_work b JOIN swarm_work_items w ON b.work_id=w.id "
        "WHERE b.member_id=? AND w.task_id IS NOT NULL "
        "UNION SELECT task_id FROM swarm_member_rounds WHERE member_id=?)",
        (member_id, member_id),
    ):
        if schedule_task_session_close(db, owner, task["id"]):
            stopped = True
    return stopped


def change_members(db, owner, sid, spec):
    from roami_agent.dispatch.swarm_plans import SwarmPlans

    action, ids = spec.get("action"), spec.get("memberIds")
    raw_remove = spec.get("removeFromDelegation", False)
    if (
        action not in ("retire", "restore", "pause_intake", "resume_intake")
        or not isinstance(ids, list)
        or not 1 <= len(ids) <= 100
        or any(not isinstance(ident, str) or not ident.strip() or len(ident) > 200 for ident in ids)
        or len(ids) != len(set(ids))
        or type(raw_remove) is not bool
    ):
        raise DomainError("INVALID_SWARM_MEMBER_LIFECYCLE")
    remove_from_delegation = raw_remove

    def apply():
        team = group(db, owner, sid)
        SwarmPlans.mutable(team, spec)
        members = []
        retire = action == "retire"
        stamp = now_ms() if retire else None
        change_intake = action in {"pause_intake", "resume_intake"}
        updated = False
        for ident in ids:
            member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=? AND id=?", (sid, ident))
            if not member:
                raise DomainError("SWARM_MEMBER_NOT_FOUND", 404)
            if change_intake:
                if member["retired_ms"] is not None:
                    raise DomainError("SWARM_MEMBER_RETIRED", 409)
                paused = int(action == "pause_intake")
                if member["intake_paused"] != paused:
                    db.execute(
                        "UPDATE swarm_members SET intake_paused=? WHERE id=?", (paused, ident)
                    )
                    member["intake_paused"] = paused
                    updated = True
            elif (member["retired_ms"] is not None) != retire:
                if retire:
                    if remove_from_delegation:
                        _prune_member_from_delegations(db, sid, ident)
                        _stop_member_sessions(db, owner, ident)
                    else:
                        require_retirement_ready(
                            db,
                            owner,
                            team,
                            member,
                            remove_from_delegation=False,
                        )
                    db.execute(
                        "UPDATE swarm_work_items SET dispatch_error='SWARM_MEMBER_RETIRED' "
                        "WHERE id IN (SELECT work_id FROM swarm_member_work WHERE member_id=?) "
                        "AND task_id IS NULL AND dispatch_error IS NULL",
                        (ident,),
                    )
                db.execute("UPDATE swarm_members SET retired_ms=? WHERE id=?", (stamp, ident))
                if not retire:
                    reset_after_restore(db, ident, now_ms())
                member["retired_ms"] = stamp
                updated = True
            members.append(
                {
                    "id": ident,
                    "name": member["name"],
                    "retiredAtMs": member["retired_ms"],
                    **({"intakePaused": bool(member["intake_paused"])} if change_intake else {}),
                }
            )
        if updated:
            db.execute("UPDATE swarm_groups SET revision=revision+1 WHERE id=?", (sid,))
            team["revision"] += 1
            changed(db, team, "swarm.members_changed")
            if action == "resume_intake":
                enqueue(db, sid, f"member-intake:{sid}:{team['revision']}")
        return {"id": sid, "revision": team["revision"], "members": members}

    return receipt(db, owner, spec.get("commandKey"), {"swarmId": sid, **spec}, apply, swarm_id=sid)


def _prune_member_from_delegations(db, sid, member_id):
    stamp = now_ms()
    for delegation in rows(
        db,
        "SELECT * FROM swarm_goal_delegations WHERE swarm_id=? AND revoked_ms IS NULL "
        "ORDER BY revision DESC",
        (sid,),
    ):
        current = json.loads(delegation["member_ids_json"] or "[]")
        if member_id not in current:
            continue
        remaining = [item for item in current if item != member_id]
        db.execute(
            "UPDATE swarm_goal_delegations SET revoked_ms=?,revoked_by_message_id=? WHERE id=?",
            (stamp, delegation["source_message_id"], delegation["id"]),
        )
        if remaining:
            previous = (
                row(
                    db,
                    "SELECT max(revision) AS revision FROM swarm_goal_delegations WHERE swarm_id=?",
                    (sid,),
                )["revision"]
                or 0
            )
            new_id = identity()
            db.execute(
                "INSERT INTO swarm_goal_delegations("
                "id,swarm_id,revision,source_message_id,source_quote,source_sha256,"
                "source_messages_json,member_ids_json,created_ms"
                ") VALUES(?,?,?,?,?,?,?,?,?)",
                (
                    new_id,
                    sid,
                    previous + 1,
                    delegation["source_message_id"],
                    delegation["source_quote"],
                    delegation["source_sha256"],
                    delegation["source_messages_json"],
                    encoded(remaining),
                    stamp,
                ),
            )
            configure_pulse(db, sid, new_id, stamp=stamp)


def require_retirement_ready(db, owner, team, member, *, remove_from_delegation=False):
    if not remove_from_delegation and row(
        db,
        "SELECT 1 FROM swarm_goal_delegations d, json_each(d.member_ids_json) m "
        "WHERE d.swarm_id=? AND d.revoked_ms IS NULL AND m.value=? LIMIT 1",
        (team["id"], member["id"]),
    ):
        raise DomainError("SWARM_MEMBER_DELEGATION_ACTIVE", 409)
    for task in rows(
        db,
        "SELECT t.* FROM tasks t WHERE t.id IN ("
        "SELECT w.task_id FROM swarm_member_work b JOIN swarm_work_items w ON b.work_id=w.id "
        "WHERE b.member_id=? UNION SELECT task_id FROM swarm_member_rounds WHERE member_id=?)",
        (member["id"], member["id"]),
    ):
        require_stopped_member_task(db, owner, team, task, allow_settled_native=True)
