"""Change the current roster without discarding a member's execution history."""

import json

from roami_agent.dispatch.swarm_member_stop import require_stopped_member_task
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_goal_pulse import configure as configure_pulse
from roami_agent.storage.swarm_member_health import reset_after_restore
from roami_agent.storage.swarm_repository import changed, enqueue, group, receipt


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
                    require_retirement_ready(
                        db,
                        owner,
                        team,
                        member,
                        remove_from_delegation=remove_from_delegation,
                    )
                    if remove_from_delegation:
                        _prune_member_from_delegations(db, sid, ident)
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
