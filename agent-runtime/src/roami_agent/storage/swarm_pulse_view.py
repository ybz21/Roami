"""Read the team's health and recovery ledgers in a single snapshot."""

import json
from collections import Counter

from roami_agent.storage import approval_gate, swarm_goal_pulse, swarm_member_health
from roami_agent.storage import swarm_goal_schedules as schedules
from roami_agent.storage.database import row, rows
from roami_agent.storage.external_action_reconciliation import unresolved_action_count
from roami_agent.storage.swarm_repository import group, team_conversations
from roami_agent.storage.swarm_work_pause import active_pause
from roami_agent.storage.transcript_repository import pending_question

HISTORY_LIMIT = 24


def snapshot(db, owner, sid):
    team = group(db, owner, sid)
    goal = row(
        db,
        "SELECT p.* FROM swarm_goal_pulse p JOIN swarm_goal_delegations d ON d.id=p.delegation_id "
        "WHERE p.swarm_id=? AND d.swarm_id=p.swarm_id AND d.revoked_ms IS NULL",
        (sid,),
    )
    history = (
        rows(
            db,
            "SELECT id AS eventId,pulse_ms AS atMs,outcome,detail_json FROM swarm_pulse_events "
            "WHERE goal_id=? ORDER BY pulse_ms DESC,id DESC LIMIT ?",
            (goal["id"], HISTORY_LIMIT),
        )[::-1]
        if goal
        else []
    )
    beats = {}
    for beat in history:
        detail = json.loads(beat.pop("detail_json"))
        for key in ("reason", "state"):
            if key in detail:
                beat[key] = detail[key]
        for member_id, state in detail.get("members", {}).items():
            beats.setdefault(member_id, []).append({"atMs": beat["atMs"], "state": state})

    approvals = approval_gate.pending_cards(db, owner, sid, diagnostics=True)
    waiting_members = {card["memberId"] for card in approvals}
    member_views = swarm_member_health.member_views(db, team, waiting_members)
    for member in member_views:
        member["history"] = beats.get(member["id"], [])

    counts = Counter(member["state"] for member in member_views)
    last = row(
        db,
        "SELECT fence_token AS fenceToken,step,status,created_ms AS atMs,"
        "json_extract(detail_json,'$.code') AS code FROM swarm_recovery_attempts "
        "WHERE swarm_id=? ORDER BY id DESC LIMIT 1",
        (sid,),
    )
    unresolved = unresolved_action_count(db, owner, team_conversations(db, team))
    breaker_open = bool(
        goal and goal["next_due_ms"] is not None and goal["breaker_opened_ms"] is not None
    )
    branch = row(
        db, "SELECT active_branch_id FROM conversations WHERE id=?", (team["conversation_id"],)
    )
    paused = bool(team["paused"] or active_pause(db, sid))
    waiting = bool(approvals or unresolved or pending_question(db, branch["active_branch_id"]))
    degraded = bool(counts["degraded"] or goal and goal["state"] == "degraded")
    return {
        "swarmId": sid,
        "revision": team["revision"],
        "archived": bool(team["archived"]),
        "state": swarm_goal_pulse.health_state(
            paused=paused, breaker_open=breaker_open, waiting=waiting, degraded=degraded
        ),
        "counts": dict(counts),
        "goal": {
            "id": goal["id"],
            "state": goal["state"],
            "intervalMs": goal["pulse_interval_ms"],
            "lastPulseMs": goal["last_pulse_ms"],
            "nextDueMs": goal["next_due_ms"],
        }
        if goal
        else None,
        "schedule": schedules.summary(db, sid),
        "history": history,
        "members": member_views,
        "approvals": approvals,
        "recovery": {
            "breakerOpen": breaker_open,
            "breakerAttempts": goal["breaker_attempts"] if goal else 0,
            "openedAtMs": goal["breaker_opened_ms"] if breaker_open else None,
            "reason": goal["stall_reason"] if breaker_open else None,
            "unresolvedCount": unresolved,
            "blocked": unresolved > 0,
            "lastAttempt": last,
        },
    }
