"""Advance a persistent member's provider generation after a proven missing session."""

from roami_agent.dispatch.swarm_provider_generations import bind_prepared_member, provider_for_work
from roami_agent.dispatch.turn_binding_recovery import recover_turn_binding
from roami_agent.protocol.errors import DomainError
from roami_agent.providers.native_revival import (
    MISSING,
    assert_revival_safe,
    revival_notice,
)
from roami_agent.storage.database import row
from roami_agent.storage.swarm_coordination_tasks import assert_dispatch_authorized
from roami_agent.storage.swarm_repository import changed
from roami_agent.storage.task_session_closures import assert_session_open


async def revive_member(executor, task, run, launch, reason=MISSING):
    owner, cid = task["owner_id"], task["origin_conversation_id"]

    def snapshot(db):
        work = row(db, "SELECT id FROM swarm_work_items WHERE task_id=?", (task["id"],))
        provider = provider_for_work(db, work["id"]) if work else None
        if (
            not provider
            or provider["owner_id"] != owner
            or provider["launch_key"] != launch["preparedFrom"]
            or provider["session_id"] != launch["sessionId"]
            or provider["executor"] != launch["executor"]
        ):
            raise DomainError(MISSING, 409)
        return work, provider

    def check(db):
        if snapshot(db) != (work, original):
            raise DomainError("SESSION_RECOVERY_BINDING_CONFLICT", 409)
        team = row(
            db,
            "SELECT * FROM swarm_groups WHERE id=? AND owner_id=?",
            (original["swarm_id"], owner),
        )
        active = row(
            db,
            "SELECT id,revision,intent_json,state FROM tasks WHERE id=? AND revision=? "
            "AND state IN ('preparing','running') AND owner_id=?",
            (task["id"], run["task_revision"], owner),
        )
        latest = row(
            db,
            "SELECT id,state,session_id FROM task_attempts WHERE task_id=? "
            "ORDER BY attempt_no DESC LIMIT 1",
            (task["id"],),
        )
        if (
            not team
            or team["conversation_id"] != cid
            or team["archived"]
            or team["paused"]
            or not active
            or active["intent_json"] != task["intent_json"]
            or not latest
            or latest["id"] != run["id"]
            or latest["session_id"] is not None
            or latest["state"] not in {"starting", "accepted"}
            or not row(
                db,
                "SELECT 1 FROM swarm_members WHERE id=? AND retired_ms IS NULL",
                (original["member_id"],),
            )
        ):
            raise DomainError("SESSION_RECOVERY_BINDING_CONFLICT", 409)
        assert_session_open(db, task["id"])
        assert_dispatch_authorized(db, task, run)
        assert_revival_safe(db, cid, original["session_id"], task_id=task["id"], run_id=run["id"])
        return (team,)

    def bind(db, proof, scope, *, rebuilt):
        (team,) = scope
        generation = original["generation"] + 1
        db.execute(
            "UPDATE swarm_members SET execution_generation=? WHERE id=? AND execution_generation=?",
            (generation, original["member_id"], original["generation"]),
        )
        bind_prepared_member(
            db,
            team,
            {"id": original["member_id"]},
            generation,
            proof,
            check_reserved_provider=executor.check_reserved_provider,
        )
        db.execute(
            "UPDATE swarm_work_items SET execution_generation=? WHERE id=? AND execution_generation=?",
            (generation, work["id"], original["generation"]),
        )
        db.execute(
            "UPDATE tasks SET intent_json=json_set(intent_json,'$.target.sessionId',?,"
            "'$.target.providerLaunchKey',?) WHERE id=? AND revision=?",
            (proof["sessionId"], proof["launchKey"], task["id"], run["task_revision"]),
        )
        db.execute("UPDATE swarm_groups SET revision=revision+1 WHERE id=?", (team["id"],))
        team["revision"] += 1
        changed(db, team, "swarm.member_provider_recovered")
        return proof

    work, original = await executor.db.call(snapshot)
    try:
        proof = await recover_turn_binding(
            executor.db,
            executor.command,
            original,
            check=check,
            bind=bind,
            target=f"member:{original['member_id']}",
            reason=reason,
        )
    except (DomainError, OSError, TimeoutError) as exc:
        code = getattr(exc, "code", "SESSION_RECOVERY_UNAVAILABLE")

        def notice(db):
            if provider_for_work(db, work["id"]) == original:
                revival_notice(db, owner, cid, original, code)

        await executor.db.call(notice, write=True)
        raise DomainError(code, 409) from exc
    return {**launch, "sessionId": proof["sessionId"], "preparedFrom": proof["launchKey"]}
