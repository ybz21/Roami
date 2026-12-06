"""Stop team work through cancellation; resume original tasks through trusted steering."""

import json

from roami_agent.dispatch.task_cancellation import request_task_cancellation
from roami_agent.dispatch.task_revisions import TaskRevisions
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_members import require_task_member_intake
from roami_agent.storage.swarm_repository import changed, enqueue, group, receipt
from roami_agent.storage.swarm_work_pause import (
    active_pause,
    assert_stopped,
    pause_targets,
    pause_view,
    set_phase,
)

RESUME_TEXT = (
    "Resume the team work paused by the user. Inspect existing task state and deliverables first; "
    "continue the original assignment, preserve completed work, and never replay an external "
    "action whose outcome is unknown. Keep the original members and executor sessions."
)


def check_paused_attempt(db, task, run):
    if error := TaskRevisions._blocked(db, task, run, {"messageId": task["origin_message_id"]}):
        raise DomainError(error, 409)


def work_pause_view(db, sid):
    return pause_view(db, sid, check_attempt=check_paused_attempt)


def _mark_paused(db, pause):
    if json.loads(pause["payload_json"]).get("phase", "pausing") != "pausing":
        return
    try:
        payload = assert_stopped(db, pause, check_attempt=check_paused_attempt)
    except DomainError:
        return
    set_phase(db, pause, payload, "paused")


def advance_pauses(db):
    for pause in rows(
        db,
        "SELECT * FROM jobs WHERE kind='swarm.work.pause' AND state='queued' "
        "AND COALESCE(json_extract(payload_json,'$.phase'),'pausing')='pausing'",
    ):
        _mark_paused(db, pause)


def _resume_key(pause_id, task_id):
    return "swarm.work.resume:" + pause_id + ":" + task_id


def _begin_resume(db, owner, team, pause):
    payload = json.loads(pause["payload_json"])
    if payload.get("phase") == "resuming":
        return payload["resumeRevision"]

    admitted = {
        target["taskId"]
        for target in payload["targets"]
        if row(
            db,
            "SELECT 1 FROM jobs WHERE kind='task.steer' AND dedupe_key=? AND aggregate_id=?",
            (
                "task.steer:" + owner + ":" + _resume_key(pause["id"], target["taskId"]),
                target["taskId"],
            ),
        )
    }
    assert_stopped(db, pause, check_attempt=check_paused_attempt, admitted=admitted)
    payload["resumeTargets"] = [
        target
        for target in payload["targets"]
        if target["taskId"] in admitted
        or row(
            db,
            "SELECT 1 FROM tasks t WHERE t.id=? AND t.state IN ('cancelled','interrupted','failed') "
            "AND NOT EXISTS(SELECT 1 FROM jobs j WHERE j.kind='task.steer' "
            "AND j.aggregate_id=t.id AND j.state='queued')",
            (target["taskId"],),
        )
    ]
    for target in payload["resumeTargets"]:
        if target["taskId"] not in admitted:
            require_task_member_intake(db, target["taskId"])
    payload["resumeRevision"] = team["revision"] + 1
    db.execute("UPDATE swarm_groups SET revision=revision+1 WHERE id=?", (team["id"],))
    team["revision"] += 1
    set_phase(db, pause, payload, "resuming")
    changed(db, team)
    return payload["resumeRevision"]


async def control_work(plans, owner, sid, spec):
    action = spec["action"]
    async with plans.lock(sid):

        def prepare(db):
            def apply():
                team = group(db, owner, sid)
                plans.mutable(team, spec)
                pause = active_pause(db, sid)
                if action == "resume_work":
                    if not pause:
                        raise DomainError("SWARM_WORK_NOT_PAUSED", 409)
                    revision = _begin_resume(db, owner, team, pause)
                    return {
                        "id": sid,
                        "revision": revision,
                        "action": action,
                        "pauseId": pause["id"],
                    }

                if pause:
                    raise DomainError("SWARM_WORK_ALREADY_PAUSED", 409)
                targets = pause_targets(db, team)
                main = row(
                    db,
                    "SELECT id FROM turns WHERE conversation_id=? AND state='running'",
                    (team["conversation_id"],),
                )
                pid = identity()
                payload = {
                    "phase": "pausing",
                    "targets": targets,
                    "mainTurnId": main["id"] if main else None,
                    "conversationId": team["conversation_id"],
                }
                db.execute(
                    "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
                    "VALUES(?,'swarm.work.pause',?,?,?,'queued',?)",
                    (pid, sid, "swarm.work.pause:" + pid, encoded(payload), now_ms()),
                )
                for target in targets:
                    request_task_cancellation(db, owner, target["taskId"])
                db.execute(
                    "UPDATE swarm_groups SET paused=1,revision=revision+1 WHERE id=?", (sid,)
                )
                team["revision"] += 1
                changed(db, team)
                return {"id": sid, "revision": team["revision"], "action": action, "pauseId": pid}

            result = receipt(
                db, owner, spec["commandKey"], {"swarmId": sid, **spec}, apply, swarm_id=sid
            )
            pause = row(db, "SELECT * FROM jobs WHERE id=?", (result["pauseId"],))
            if (
                action == "resume_work"
                and pause["state"] == "queued"
                and (json.loads(pause["payload_json"]).get("phase") != "resuming")
            ):
                # Older runtimes wrote a resume receipt before recording progress.
                _begin_resume(db, owner, group(db, owner, sid), pause)
                pause = row(db, "SELECT * FROM jobs WHERE id=?", (pause["id"],))
            return result, pause

        result, pause = await plans.db.call(prepare, write=True)
        if pause["state"] == "done":
            return result
        payload = json.loads(pause["payload_json"])

        if action == "pause_work":
            if payload.get("phase", "pausing") == "pausing":
                if payload["mainTurnId"]:
                    if plans.chat is None:
                        raise DomainError("AGENT_RUNTIME_UNAVAILABLE", 503)
                    await plans.chat.interrupt(
                        owner,
                        payload["conversationId"],
                        "swarm.work.stop:" + pause["id"],
                        expected_turn_id=payload["mainTurnId"],
                        pause_id=pause["id"],
                    )
                await plans.db.call(lambda db: _mark_paused(db, pause), write=True)
        else:
            for target in payload["resumeTargets"]:
                await plans.tasks.revisions.request(
                    owner,
                    target["taskId"],
                    RESUME_TEXT,
                    target["revision"],
                    _resume_key(pause["id"], target["taskId"]),
                )
            main = await plans.db.call(
                lambda db: row(db, "SELECT state FROM turns WHERE id=?", (payload["mainTurnId"],))
            )
            if main and main["state"] == "interrupted":
                if plans.chat is None:
                    raise DomainError("AGENT_RUNTIME_UNAVAILABLE", 503)
                await plans.chat.submit(
                    owner,
                    payload["conversationId"],
                    "swarm.work.resume:" + pause["id"],
                    RESUME_TEXT,
                )

            def finish(db):
                team = group(db, owner, sid)
                set_phase(db, pause, payload, "done")
                db.execute("UPDATE swarm_groups SET paused=0 WHERE id=?", (sid,))
                changed(db, team)
                enqueue(db, sid, identity())

            await plans.db.call(finish, write=True)
    plans.wakeup.set()
    return result
