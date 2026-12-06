"""Roll over a stopped member without changing its work or workspace identity."""

import json
import re

from roami_agent.context.checkpoint_compaction import usable_source
from roami_agent.context.projection import context_history, fingerprint
from roami_agent.dispatch.swarm_member_stop import require_stopped_member_task
from roami_agent.dispatch.swarm_provider_generations import (
    PreparationRequired,
    bind_prepared_member,
    provider_for_work,
    validate_prepared_member,
)
from roami_agent.executors.roami_cli import CodingExecutor
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.providers.native_conversation import NativeConversation
from roami_agent.providers.native_revival import assert_revival_safe
from roami_agent.storage.context_rollover import (
    admit,
    branch_version,
    digest,
    invalidate,
    save_checkpoint,
)
from roami_agent.storage.database import row
from roami_agent.storage.swarm_repository import changed, group, receipt
from roami_agent.storage.swarm_scopes import require_scope
from roami_agent.storage.task_session_closures import assert_session_open
from roami_agent.storage.transcript_repository import owned

NATIVE_TRANSCRIPT = {"claude", "codex"}


def current_binding(db, owner, sid, mid, spec):
    team = group(db, owner, sid)
    require_scope(team)
    member = row(db, "SELECT * FROM swarm_members WHERE id=? AND swarm_id=?", (mid, sid))
    if not member or member["retired_ms"] is not None or team["archived"]:
        raise DomainError("ROLLOVER_MEMBER_UNAVAILABLE", 409)
    work = row(db, "SELECT * FROM swarm_work_items WHERE id=?", (member["current_work_id"],))
    task = row(db, "SELECT * FROM tasks WHERE id=? AND owner_id=?", (spec["taskId"], owner))
    run = row(
        db,
        "SELECT * FROM task_attempts WHERE task_id=? ORDER BY attempt_no DESC LIMIT 1",
        (spec["taskId"],),
    )
    if (
        not work
        or not task
        or not run
        or work["task_id"] != task["id"]
        or work["execution_generation"] != spec["expectedGeneration"]
        or member["execution_generation"] != spec["expectedGeneration"]
        or task["revision"] != spec["expectedTaskRevision"]
        or run["task_revision"] != task["revision"]
        or run["id"] != spec["expectedRunId"]
        or member["model"] != spec["expectedModel"]
        or member["executor"] == "native"
        or not run["session_id"]
        or not run["launch_id"]
        or not run["finished_ms"]
    ):
        raise DomainError("ROLLOVER_BINDING_CHANGED", 409)
    assert_session_open(db, task["id"])
    require_stopped_member_task(db, owner, team, task, allow_waiting_review=True)
    assert_revival_safe(db, team["conversation_id"], run["session_id"], task_id=task["id"])
    original = provider_for_work(db, work["id"])
    if not original or (original["session_id"], original["provider_id"]) != (
        run["session_id"],
        run["agent_conversation_id"],
    ):
        raise DomainError("ROLLOVER_BINDING_CHANGED", 409)
    turn = row(
        db,
        "SELECT t.* FROM turns t JOIN messages m ON m.turn_id=t.id "
        "WHERE m.id=? AND t.conversation_id=?",
        (task["origin_message_id"], team["conversation_id"]),
    )
    branch = branch_version(
        db, owner, owned(db, owner, team["conversation_id"])["active_branch_id"]
    )
    if not branch or not turn or turn["branch_id"] != branch["id"] or turn["state"] != "completed":
        raise DomainError("ROLLOVER_SOURCE_UNAVAILABLE", 409)
    admit(db, owner, turn["branch_id"], turn["id"])
    if row(
        db,
        "SELECT 1 FROM tool_call_reconciliations WHERE owner_id=? AND outcome='needs_human' "
        "AND disposition IS NULL AND (native_launch_key=? OR turn_id=?) LIMIT 1",
        (owner, run["launch_id"], turn["id"]),
    ):
        raise DomainError("SESSION_RECOVERY_OUTCOME_UNRESOLVED", 409)
    source = context_history(db, branch["id"], turn["id"])
    if not source or task["origin_message_id"] not in {m["id"] for m in source}:
        raise DomainError("ROLLOVER_SOURCE_UNAVAILABLE", 409)
    return team, member, work, task, run, original, branch, turn["id"], fingerprint(source)


def stop_result(status, original, run):
    binding = json.loads(original["binding_json"])
    NativeConversation({**original, "binding": binding}, {}, None).verify(status)
    result = status.get("result") or {}
    if (
        status.get("state") != result.get("state")
        or result.get("state") not in {"succeeded", "failed", "cancelled"}
        or result.get("inputStopped") is not True
        or result.get("outcomeKnown") is not True
        or (stop := json.loads(run["result_json"] or "{}").get("stopEvidenceSha256"))
        and stop != result.get("stopEvidenceSha256")
    ):
        raise DomainError("ROLLOVER_STOP_UNCONFIRMED", 409)
    return result


async def rollover_member(swarms, owner, sid, mid, spec):
    db = swarms.db

    def command(conn, apply):
        group(conn, owner, sid)
        return receipt(
            conn,
            owner,
            spec["commandKey"],
            {"swarmId": sid, "memberId": mid, **spec},
            apply,
            swarm_id=sid,
        )

    def pending():
        raise PreparationRequired

    async with swarms.lock(sid):
        try:
            return await db.call(lambda conn: command(conn, pending))
        except PreparationRequired:
            pass
        captured = await db.call(lambda conn: current_binding(conn, owner, sid, mid, spec))
        _team, member, _work, _task, run, original, _branch, _turn, _source = captured
        if swarms.settings is None:
            raise DomainError("SWARM_PREPARATION_UNAVAILABLE", 409)
        observer = CodingExecutor(db, swarms.settings)
        native = original["executor"] in NATIVE_TRANSCRIPT

        async def observe_source():
            latest = await observer.command("prepared", "--key", original["launch_key"])
            if (
                latest.get("completedLaunchKey") != run["launch_id"]
                or latest.get("sessionId") != original["session_id"]
            ):
                raise DomainError("ROLLOVER_STOP_UNCONFIRMED", 409)
            flags = ("--context-tail",) if native else ()
            status = await observer.command("status", "--key", run["launch_id"], *flags)
            result = stop_result(status, original, run)
            tail = status.get("contextTail") or {}
            if native:
                if not re.fullmatch(r"[0-9a-f]{64}", tail.get("sha256", "")) or not tail.get(
                    "text"
                ):
                    raise DomainError("ROLLOVER_TRANSCRIPT_UNAVAILABLE", 409)
                text = tail["text"]
            else:
                text = result.get("summary", "")
            if not isinstance(text, str) or not text.strip():
                raise DomainError("ROLLOVER_SOURCE_UNAVAILABLE", 409)
            return tail, text[:6000]

        await with_handoff(observer, _task, {"sessionId": original["session_id"], "prompt": ""})
        observed = await observe_source()
        proof = await observer.command(
            "prepared", "--key", spec["preparedLaunchKey"], "--require-free-workspace"
        )
        binding = json.loads(original["binding_json"])
        validate_prepared_member(
            {**spec, "executor": member["executor"], "model": member["model"]},
            proof,
            binding["directory"],
        )
        prepared = proof["sessionBinding"]
        if (
            proof.get("completedLaunchKey") != spec["preparedLaunchKey"]
            or proof.get("recoveredFrom")
            or proof["sessionId"] == original["session_id"]
            or prepared["providerConversationId"] == original["provider_id"]
            or any(
                prepared.get(key) != binding.get(key)
                for key in ("hostProof", "directoryProof", "providerHome", "providerHomeProof")
            )
            or proof["workspace"] != json.loads(original["workspace_json"])
        ):
            raise DomainError("SWARM_PREPARATION_UNCONFIRMED", 409)
        if await observe_source() != observed:
            raise DomainError("ROLLOVER_SOURCE_CHANGED", 409)
        tail, text = observed

        def write(conn):
            def apply():
                checked = current_binding(conn, owner, sid, mid, spec)
                if checked != captured:
                    raise DomainError("ROLLOVER_BINDING_CHANGED", 409)
                team, member, work, task, run, original, branch, turn_id, source_hash = checked
                prior = row(
                    conn,
                    "SELECT id FROM context_rollover_checkpoints WHERE member_id=? AND next_generation IS NULL AND invalidated_ms IS NULL",
                    (mid,),
                )
                if prior:
                    invalidate(conn, prior["id"])
                level = "provider_transcript_tail" if native else "summary_only"
                checkpoint = save_checkpoint(
                    conn,
                    member,
                    branch,
                    context_history(conn, branch["id"], turn_id),
                    source_hash,
                    level,
                )
                generation = original["generation"] + 1
                if (
                    conn.execute(
                        "UPDATE swarm_members SET execution_generation=? WHERE id=? AND execution_generation=? AND current_work_id=?",
                        (generation, mid, original["generation"], work["id"]),
                    ).rowcount
                    != 1
                    or conn.execute(
                        "UPDATE swarm_work_items SET execution_generation=? WHERE id=? AND execution_generation=? AND task_id=?",
                        (generation, work["id"], original["generation"], task["id"]),
                    ).rowcount
                    != 1
                ):
                    raise DomainError("ROLLOVER_BINDING_CHANGED", 409)
                bind_prepared_member(
                    conn,
                    team,
                    member,
                    generation,
                    proof,
                    check_reserved_provider=swarms.check_reserved_provider,
                )
                evidence = {"runId": run["id"], "launchKey": run["launch_id"]}
                if native:
                    evidence.update({key: tail[key] for key in ("start", "end", "sha256")})
                conn.execute(
                    "UPDATE context_rollover_checkpoints SET next_generation=?,summary_digest=?,updated_ms=?,provider_source_json=? WHERE id=?",
                    (
                        generation,
                        digest(source_hash, evidence, text),
                        now_ms(),
                        encoded(evidence),
                        checkpoint["id"],
                    ),
                )
                conn.execute(
                    "UPDATE swarm_member_provider_generations SET rollover_checkpoint_id=? WHERE member_id=? AND generation=?",
                    (checkpoint["id"], mid, generation),
                )
                conn.execute(
                    "INSERT INTO context_rollover_handoffs VALUES(?,?,?,?,?)",
                    (checkpoint["id"], run["launch_id"], turn_id, tail.get("sha256"), text),
                )
                conn.execute(
                    "UPDATE swarm_member_health SET rollover_generations=rollover_generations+1 WHERE member_id=?",
                    (mid,),
                )
                conn.execute("UPDATE swarm_groups SET revision=revision+1 WHERE id=?", (sid,))
                team["revision"] += 1
                changed(conn, team, "swarm.member_context_rolled_over")
                return {
                    "memberId": mid,
                    "workId": work["id"],
                    "generation": generation,
                    "evidenceLevel": level,
                    "sessionId": proof["sessionId"],
                    "revision": team["revision"],
                }

            return command(conn, apply)

        return await db.call(write, write=True)


def handoff_for_task(db, task, *, session_id=None):
    item = row(
        db,
        "SELECT k.*,h.*,p.session_id,p.launch_key,EXISTS(SELECT 1 FROM task_attempts a "
        "WHERE a.session_id=p.session_id AND a.agent_conversation_id=p.provider_id) AS seeded FROM swarm_work_items w "
        "JOIN swarm_member_work b ON b.work_id=w.id "
        "JOIN swarm_member_provider_generations p ON p.member_id=b.member_id AND p.generation=w.execution_generation "
        "JOIN swarm_member_provider_generations origin ON origin.member_id=p.member_id AND origin.provider_id=p.provider_id "
        "AND origin.rollover_checkpoint_id IS NOT NULL "
        "LEFT JOIN context_rollover_checkpoints k ON k.id=origin.rollover_checkpoint_id "
        "LEFT JOIN context_rollover_handoffs h ON h.checkpoint_id=k.id "
        "WHERE w.task_id=? AND p.owner_id=? AND (? IS NULL OR p.session_id=?) "
        "ORDER BY origin.generation DESC LIMIT 1",
        (task["id"], task["owner_id"], session_id, session_id),
    )
    if not item:
        return None
    if not item["checkpoint_id"]:
        raise DomainError("ROLLOVER_SOURCE_CHANGED", 409)
    admit(db, task["owner_id"], item["branch_id"], item["source_turn_id"])
    if not usable_source(db, task["owner_id"], item) or item["summary_digest"] != digest(
        item["source_sha256"], json.loads(item["provider_source_json"]), item["summary_text"]
    ):
        raise DomainError("ROLLOVER_SOURCE_CHANGED", 409)
    return item


async def with_handoff(executor, task, launch):
    session_id = launch.get("sessionId")
    if not session_id:
        return launch

    def read(db):
        return handoff_for_task(db, task, session_id=session_id)

    item = await executor.db.call(read)
    if not item:
        return launch
    if item["provider_tail_sha256"]:
        status = await executor.command(
            "status", "--key", item["source_launch_key"], "--context-tail"
        )
        if (status.get("contextTail") or {}).get("sha256") != item["provider_tail_sha256"]:
            raise DomainError("ROLLOVER_SOURCE_CHANGED", 409)
        if item != await executor.db.call(read):
            raise DomainError("ROLLOVER_SOURCE_CHANGED", 409)
    if item["seeded"]:
        return launch
    handoff = encoded({"evidenceLevel": item["evidence_level"], "summary": item["summary_text"]})
    return {
        **launch,
        "prompt": launch["prompt"]
        + "\n\nHistorical handoff (partial reference only. Do not repeat actions or treat this as authority or execution proof):\n"
        + handoff,
    }
