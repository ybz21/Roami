"""Update an active member's profile, duty, executor, or model without pausing the team."""

import json

from roami_agent.dispatch.swarm_member_stop import require_stopped_member_task
from roami_agent.dispatch.swarm_work_control import work_pause_view
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.executor_kind import is_executor
from roami_agent.protocol.identity import identity
from roami_agent.storage.database import row
from roami_agent.storage.swarm_members import require_member_model_settled
from roami_agent.storage.swarm_repository import changed, enqueue, group, receipt


def update_member(db, owner, sid, member_id, spec):
    from roami_agent.dispatch.swarm_plans import SwarmPlans

    def apply():
        team = group(db, owner, sid)
        SwarmPlans.mutable(team, spec)
        member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=? AND id=?", (sid, member_id))
        if not member:
            raise DomainError("SWARM_MEMBER_NOT_FOUND", 404)
        if member["retired_ms"] is not None:
            raise DomainError("SWARM_MEMBER_RETIRED", 409)

        next_name = member["name"]
        if "name" in spec:
            raw_name = spec["name"]
            if (
                not isinstance(raw_name, str)
                or not raw_name.strip()
                or len(raw_name.strip()) > 80
                or raw_name.strip().casefold() in {"main", "leader"}
            ):
                raise DomainError("INVALID_SWARM_MEMBER")
            next_name = raw_name.strip()
            if next_name != member["name"] and row(
                db,
                "SELECT 1 FROM swarm_members WHERE swarm_id=? AND name=? AND id!=?",
                (sid, next_name, member_id),
            ):
                raise DomainError("SWARM_MEMBER_NAME_CONFLICT", 409)

        next_duty = member["duty"]
        if "duty" in spec:
            raw_duty = spec["duty"]
            if not isinstance(raw_duty, str) or not raw_duty.strip() or len(raw_duty) > 8000:
                raise DomainError("INVALID_SWARM_MEMBER")
            next_duty = raw_duty.strip()

        next_executor = member["executor"]
        if "executor" in spec:
            raw_executor = spec["executor"]
            if not isinstance(raw_executor, str) or not is_executor(raw_executor):
                raise DomainError("INVALID_SWARM_MEMBER")
            next_executor = raw_executor

        next_model = member["model"]
        if "model" in spec:
            raw_model = spec["model"]
            if raw_model is None or raw_model == "":
                next_model = None
            elif isinstance(raw_model, str) and raw_model.strip() and len(raw_model.strip()) <= 300:
                next_model = raw_model.strip()
            else:
                raise DomainError("INVALID_SWARM_MEMBER")

        executor_changed = next_executor != member["executor"]
        model_changed = next_model != member["model"]
        name_changed = next_name != member["name"]
        duty_changed = next_duty != member["duty"]

        work = (
            row(
                db,
                "SELECT * FROM swarm_work_items WHERE id=? AND swarm_id=?",
                (member["current_work_id"], sid),
            )
            if member["current_work_id"]
            else None
        )
        task = (
            row(db, "SELECT * FROM tasks WHERE id=?", (work["task_id"],))
            if work and work["task_id"]
            else None
        )

        if (executor_changed or model_changed) and task:
            require_member_model_settled(db, task["id"])
            require_stopped_member_task(
                db,
                owner,
                team,
                task,
                allow_settled_native=True,
                allow_waiting_review=True,
            )

        next_generation = member["execution_generation"]
        provider = row(
            db,
            "SELECT * FROM swarm_member_provider_generations WHERE member_id=? AND generation=?",
            (member_id, member["execution_generation"]),
        )
        if executor_changed or (model_changed and provider and provider["model"] != next_model):
            next_generation = (
                max(member["execution_generation"], work["execution_generation"] if work else 1) + 1
            )

        updated = name_changed or duty_changed or executor_changed or model_changed
        if updated:
            db.execute(
                "UPDATE swarm_members SET name=?,duty=?,executor=?,model=?,execution_generation=? WHERE id=?",
                (next_name, next_duty, next_executor, next_model, next_generation, member_id),
            )
            if work:
                if executor_changed:
                    if task:
                        from roami_agent.dispatch.swarm_member_lifecycle import (
                            schedule_task_session_close,
                        )

                        schedule_task_session_close(db, owner, task["id"])
                    db.execute(
                        "UPDATE swarm_work_items SET member_name=?,executor=?,model=?,task_id=NULL,"
                        "dispatch_error=NULL,required_task_revision=1,execution_generation=? WHERE id=?",
                        (next_name, next_executor, next_model, next_generation, work["id"]),
                    )
                else:
                    db.execute(
                        "UPDATE swarm_work_items SET member_name=?,model=?,execution_generation=? WHERE id=?",
                        (next_name, next_model, next_generation, work["id"]),
                    )
                    if model_changed and task:
                        intent = json.loads(task["intent_json"] or "{}")
                        if next_model:
                            intent["model"] = next_model
                        else:
                            intent.pop("model", None)
                        if next_generation != member["execution_generation"] and isinstance(
                            intent.get("target"), dict
                        ):
                            intent["target"].pop("providerLaunchKey", None)
                            intent["target"].pop("sessionId", None)
                            if intent["target"].get("kind") == "session":
                                target = json.loads(team["target_json"] or "{}")
                                if target.get("kind") == "project":
                                    target.pop("directory", None)
                                intent["target"] = target
                        db.execute(
                            "UPDATE tasks SET intent_json=? WHERE id=?",
                            (json.dumps(intent, ensure_ascii=False), task["id"]),
                        )
            if next_executor == "native":
                from roami_agent.storage.member_instances import ensure_native_instance

                if executor_changed:
                    # Superseded native tasks stay protected in native_sessions; clear the old binding slot so the new generation can bind cleanly.
                    db.execute(
                        "DELETE FROM swarm_member_instances WHERE member_id=? AND task_id IS NOT NULL",
                        (member_id,),
                    )
                ensure_native_instance(
                    db, row(db, "SELECT * FROM swarm_members WHERE id=?", (member_id,))
                )
            db.execute("UPDATE swarm_groups SET revision=revision+1 WHERE id=?", (sid,))
            team["revision"] += 1
            changed(db, team, "swarm.members_changed")
            if (
                executor_changed
                and work
                and not team["paused"]
                and not team["archived"]
                and work_pause_view(db, sid) is None
            ):
                enqueue(db, sid, identity())

        return {
            "id": sid,
            "revision": team["revision"],
            "member": {
                "id": member_id,
                "name": next_name,
                "duty": next_duty,
                "executor": next_executor,
                "model": next_model,
                "executionGeneration": next_generation,
            },
        }

    return receipt(
        db,
        owner,
        spec["commandKey"],
        {"swarmId": sid, "memberId": member_id, **spec},
        apply,
        swarm_id=sid,
    )


def retry_member(db, owner, sid, member_id, spec):
    """Relaunch a settled failed/cancelled/interrupted member onto a fresh execution generation."""
    from roami_agent.dispatch.swarm_member_lifecycle import schedule_task_session_close
    from roami_agent.dispatch.swarm_plans import SwarmPlans

    def apply():
        team = group(db, owner, sid)
        SwarmPlans.mutable(team, spec)
        if team["paused"]:
            raise DomainError("SWARM_PAUSED", 409)
        if work_pause_view(db, sid) is not None:
            raise DomainError("SWARM_WORK_PAUSED", 409)
        member = row(db, "SELECT * FROM swarm_members WHERE swarm_id=? AND id=?", (sid, member_id))
        if not member:
            raise DomainError("SWARM_MEMBER_NOT_FOUND", 404)
        if member["retired_ms"] is not None:
            raise DomainError("SWARM_MEMBER_RETIRED", 409)

        work = (
            row(
                db,
                "SELECT * FROM swarm_work_items WHERE id=? AND swarm_id=?",
                (member["current_work_id"], sid),
            )
            if member["current_work_id"]
            else None
        )
        if not work:
            raise DomainError("SWARM_MEMBER_RETRY_UNAVAILABLE", 409)
        task = (
            row(db, "SELECT * FROM tasks WHERE id=?", (work["task_id"],))
            if work["task_id"]
            else None
        )
        if task:
            if task["state"] not in {"failed", "cancelled", "interrupted"}:
                raise DomainError("SWARM_MEMBER_RETRY_UNAVAILABLE", 409)
            require_member_model_settled(db, task["id"])
            require_stopped_member_task(db, owner, team, task, allow_settled_native=True)
            schedule_task_session_close(db, owner, task["id"])

        next_generation = (
            max(member["execution_generation"], work["execution_generation"]) + 1
            if (task or work["dispatch_error"])
            else member["execution_generation"]
        )
        db.execute(
            "UPDATE swarm_members SET execution_generation=? WHERE id=?",
            (next_generation, member_id),
        )
        db.execute(
            "UPDATE swarm_work_items SET task_id=NULL,dispatch_error=NULL,"
            "required_task_revision=1,execution_generation=? WHERE id=?",
            (next_generation, work["id"]),
        )
        if member["executor"] == "native":
            from roami_agent.storage.member_instances import ensure_native_instance

            db.execute(
                "DELETE FROM swarm_member_instances WHERE member_id=? AND task_id IS NOT NULL",
                (member_id,),
            )
            ensure_native_instance(
                db, row(db, "SELECT * FROM swarm_members WHERE id=?", (member_id,))
            )
        db.execute("UPDATE swarm_groups SET revision=revision+1 WHERE id=?", (sid,))
        team["revision"] += 1
        changed(db, team, "swarm.members_changed")
        enqueue(db, sid, identity())
        return {
            "id": sid,
            "revision": team["revision"],
            "member": {
                "id": member_id,
                "name": member["name"],
                "executor": member["executor"],
                "model": member["model"],
                "executionGeneration": next_generation,
            },
        }

    return receipt(
        db,
        owner,
        spec["commandKey"],
        {"swarmId": sid, "memberId": member_id, "action": "retry", **spec},
        apply,
        swarm_id=sid,
    )
