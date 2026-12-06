"""Replay a versioned member checkpoint after consecutive compaction failures."""

import json

from roami_agent.context.projection import (
    Context,
    context_history,
    fingerprint,
    model_messages,
    projection_policy,
)
from roami_agent.context.retention_policy import complete_groups
from roami_agent.context.token_estimate import messages_tokens, text_tokens
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.replies.notifications import Notifications
from roami_agent.storage.context_rollover import (
    admit,
    branch_version,
    checkpoint_branch,
    digest,
    invalidate,
    save_checkpoint,
    source_range,
)
from roami_agent.storage.database import event, row

FAILURE_THRESHOLD = 2


def usable_source(db, owner, checkpoint):
    branch = checkpoint_branch(db, owner, checkpoint)
    if not branch:
        return None
    interval = json.loads(checkpoint["source_range"])
    source = context_history(db, branch["id"])[: interval["count"]]
    if (
        not source
        or source_range(source) != interval
        or fingerprint(source) != checkpoint["source_sha256"]
    ):
        return None
    return branch, source


def replay_summary(messages, budget):
    """A deterministic extract when the summarization route has stopped making progress."""
    if budget < 32:
        return None
    heading = "Historical excerpts (partial, no execution or authorization proof):"
    excerpts = []
    remaining = budget - text_tokens(heading) - 4
    for message in reversed(messages):
        if message["role"] not in {"user", "assistant"} or not message["content"].strip():
            continue
        text = message["content"].strip()[:480]
        excerpt = encoded([message["role"], text])
        while text and text_tokens(excerpt) + 2 > remaining:
            text = text[: len(text) // 2]
            excerpt = encoded([message["role"], text])
        if not text:
            break
        excerpts.append(excerpt)
        remaining -= text_tokens(excerpt) + 2
    if not excerpts:
        return None
    return heading + "\n" + "\n".join(reversed(excerpts))


def _checkpoint_job(db, job_id, safe_turn_id):
    job = row(
        db, "SELECT * FROM jobs WHERE id=? AND kind='context.compact' AND state='queued'", (job_id,)
    )
    if not job:
        return None
    payload = json.loads(job["payload_json"])
    owner, branch_id = payload["ownerId"], payload["branchId"]
    branch = branch_version(db, owner, branch_id)
    member = row(
        db,
        "SELECT m.*,g.conversation_id AS main_cid FROM swarm_member_instances i "
        "JOIN swarm_members m ON m.id=i.member_id JOIN swarm_groups g ON g.id=m.swarm_id "
        "WHERE i.conversation_id=? AND i.owner_id=? AND m.retired_ms IS NULL AND g.archived=0",
        (payload["conversationId"], owner),
    )
    if not branch or not member or branch["conversation_id"] != payload["conversationId"]:
        return None
    if row(
        db,
        "SELECT 1 FROM turns WHERE branch_id=? AND state='running' AND id IS NOT ?",
        (branch_id, safe_turn_id),
    ):
        return None
    try:
        admit(db, owner, branch_id, safe_turn_id)
    except DomainError:
        return None
    current = row(
        db,
        "SELECT * FROM context_rollover_checkpoints WHERE member_id=? "
        "AND invalidated_ms IS NULL AND next_generation IS NULL",
        (member["id"],),
    )
    if current and (
        current["generation"] != member["execution_generation"]
        or current["branch_id"] != branch_id
        or not usable_source(db, owner, current)
    ):
        invalidate(db, current["id"])
        current = None
    if current is None or current["snapshot_id"]:
        history = context_history(db, branch_id)
        stopped = {
            r[0]
            for r in db.execute(
                "SELECT id FROM turns WHERE conversation_id=? AND state='completed'",
                (branch["conversation_id"],),
            )
        }
        start = next((i for i, m in enumerate(history) if m["turn_id"]), len(history))
        end = max(
            (
                start + stop
                for _, _, stop, _ in complete_groups(history[start:], stopped)
                if history[start + stop - 1]["role"] == "assistant"
                and history[start + stop - 1]["status"] == "completed"
                and not json.loads(history[start + stop - 1]["content_json"]).get("tool_calls")
            ),
            default=0,
        )
        if not end:
            return None
        source = history[:end]
        if not current or current["source_sha256"] != fingerprint(source):
            if current:
                invalidate(db, current["id"])
            current = save_checkpoint(
                db, member, branch, source, fingerprint(source), "runtime_transcript"
            )
    payload["checkpointId"] = current["id"]
    db.execute("UPDATE jobs SET payload_json=? WHERE id=?", (encoded(payload), job_id))
    return owner, member, current


class CheckpointedContext(Context):
    async def run(self, job_id, *, safe_turn_id=None, target_tokens=None):
        captured = await self.db.call(
            lambda db: _checkpoint_job(db, job_id, safe_turn_id), write=True
        )
        if not captured:
            return await super().run(job_id, safe_turn_id=safe_turn_id, target_tokens=target_tokens)
        owner, member, checkpoint = captured

        def replay(db, *, after_failure):
            job = row(db, "SELECT * FROM jobs WHERE id=?", (job_id,))
            current = row(
                db, "SELECT * FROM context_rollover_checkpoints WHERE id=?", (checkpoint["id"],)
            )
            if not job or not current or job["state"] != ("failed" if after_failure else "queued"):
                return False
            payload = json.loads(job["payload_json"])
            live = usable_source(db, owner, current)
            if not live:
                invalidate(db, current["id"])
                return False
            try:
                admit(db, owner, current["branch_id"], safe_turn_id)
            except DomainError:
                return False
            branch, source = live
            recent = db.execute(
                "SELECT id,state,json_extract(payload_json,'$.state') FROM jobs "
                "WHERE kind='context.compact' AND json_extract(payload_json,'$.checkpointId')=? "
                "AND (state='failed' OR (state='done' AND json_extract(payload_json,'$.state')='completed')) "
                "ORDER BY rowid DESC LIMIT 2",
                (current["id"],),
            ).fetchall()
            failures = next(
                (i for i, result in enumerate(recent) if result[1] == "done"), len(recent)
            )
            if current["snapshot_id"]:
                failures = max(failures, FAILURE_THRESHOLD)
            db.execute(
                "UPDATE context_rollover_checkpoints SET failures=?,last_failed_job_id=?,updated_ms=? WHERE id=?",
                (failures, recent[0][0] if failures and recent else None, now_ms(), current["id"]),
            )
            if failures < FAILURE_THRESHOLD:
                return False
            Notifications.publish_system_in_transaction(
                db,
                owner,
                member["main_cid"],
                source="context_rollover",
                priority="attention",
                dedupe_key=current["id"],
                notice_code="CONTEXT_COMPACT_STALLED",
                notice_args={"member": member["name"]},
            )
            messages = model_messages(source, self.db.message_content)
            size = messages_tokens(messages)
            budget = min(1500, size // 3)
            requested = target_tokens if target_tokens is not None else payload["targetTokens"]
            if requested is not None:
                tail = context_history(db, branch["id"])[len(source) :]
                budget = min(
                    budget,
                    requested - messages_tokens(model_messages(tail, self.db.message_content)),
                )
            text = replay_summary(messages, budget)
            if text is None:
                if not after_failure:
                    payload.update(state="failed", error="CONTEXT_COMPACT_STALLED")
                    db.execute(
                        "UPDATE jobs SET state='failed',payload_json=? WHERE id=?",
                        (encoded(payload), job_id),
                    )
                return True
            snapshot, stamp = identity(), now_ms()
            summary = {
                "text": text,
                "sourceIds": [m["id"] for m in source],
                "checkpointId": current["id"],
            }
            db.execute(
                "INSERT INTO context_snapshots(id,branch_id,cut_seq,ancestry_sha256,source_sha256,"
                "branch_epoch,policy_version,memory_epoch,summary_json,state,created_ms) "
                "VALUES(?,?,?,?,?,?,?,?,?,'ready',?)",
                (
                    snapshot,
                    branch["id"],
                    source[-1]["seq"],
                    current["source_sha256"],
                    current["source_sha256"],
                    branch["epoch"],
                    projection_policy(source, self.db.message_content),
                    branch["memory_epoch"],
                    encoded(summary),
                    stamp,
                ),
            )
            db.execute(
                "UPDATE context_rollover_checkpoints SET summary_digest=?,snapshot_id=?,updated_ms=? WHERE id=?",
                (digest(current["source_sha256"], text), snapshot, stamp, current["id"]),
            )
            payload.pop("error", None)
            payload.update(state="completed", snapshotId=snapshot, checkpointId=current["id"])
            db.execute(
                "UPDATE jobs SET state='done',payload_json=? WHERE id=?", (encoded(payload), job_id)
            )
            event(
                db,
                payload["conversationId"],
                "context.compaction.completed",
                {"operationId": job_id, "snapshotId": snapshot},
            )
            return True

        if await self.db.call(lambda db: replay(db, after_failure=False), write=True):
            return
        await super().run(job_id, safe_turn_id=safe_turn_id, target_tokens=target_tokens)

        await self.db.call(lambda db: replay(db, after_failure=True), write=True)
