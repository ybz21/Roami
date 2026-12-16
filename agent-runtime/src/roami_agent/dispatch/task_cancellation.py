"""Transactional cancellation of a task tree and its outstanding verification jobs."""

import json

from roami_agent.conversation.activity_events import activity_event as event
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row, rows

TERMINAL = {"succeeded", "failed", "cancelled", "interrupted"}


def request_task_cancellation(db, owner, task_id):
    root = row(db, "SELECT * FROM tasks WHERE id=? AND owner_id=?", (task_id, owner))
    if not root:
        raise DomainError("TASK_NOT_FOUND", 404)
    children = rows(
        db,
        "WITH RECURSIVE tree(id) AS (SELECT ? UNION ALL "
        "SELECT t.id FROM tasks t JOIN tree ON t.parent_task_id=tree.id) "
        "SELECT t.* FROM tasks t JOIN tree ON tree.id=t.id",
        (task_id,),
    )
    for task in children:
        if task["state"] not in TERMINAL:
            db.execute(
                "UPDATE tasks SET state='cancelling',updated_ms=? WHERE id=?",
                (now_ms(), task["id"]),
            )
            event(
                db,
                task["origin_conversation_id"],
                "task.cancelling",
                {"taskId": task["id"]},
                task_id=task["id"],
            )
            run = row(
                db,
                "SELECT id FROM task_attempts WHERE task_id=? AND task_revision=? "
                "AND result_json IS NOT NULL ORDER BY attempt_no DESC LIMIT 1",
                (task["id"], task["revision"]),
            )
            if run:
                db.execute(
                    "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
                    "VALUES(?,'task.verify',?,?,?,'queued',?) "
                    "ON CONFLICT(dedupe_key) DO UPDATE SET state='queued',available_ms=excluded.available_ms "
                    "WHERE jobs.state IN ('done','failed')",
                    (
                        identity(),
                        task["id"],
                        "verify:" + run["id"],
                        encoded({"runId": run["id"]}),
                        now_ms(),
                    ),
                )
    return {
        "taskId": task_id,
        "state": root["state"] if root["state"] in TERMINAL else "cancelling",
    }


class TaskCancellationMixin:
    @staticmethod
    def cancel_forgotten_in_transaction(db, owner):
        affected = rows(
            db,
            "SELECT t.id FROM tasks t JOIN context_omissions o "
            "ON o.owner_id=t.owner_id AND o.message_id=t.origin_message_id "
            "WHERE t.owner_id=? AND t.state NOT IN "
            "('succeeded','failed','cancelled','interrupted','cancelling')",
            (owner,),
        )
        for task in affected:
            current = row(db, "SELECT state FROM tasks WHERE id=?", (task["id"],))
            if current["state"] != "cancelling":
                request_task_cancellation(db, owner, task["id"])

    async def cancel(self, owner, task_id, *, expected_revision=None):
        return await self.db.call(
            lambda db: self.cancel_in_transaction(
                db, owner, task_id, expected_revision=expected_revision
            ),
            write=True,
        )

    @staticmethod
    def cancel_in_transaction(db, owner, task_id, *, expected_revision=None):
        if expected_revision is not None:
            current = row(
                db, "SELECT revision FROM tasks WHERE id=? AND owner_id=?", (task_id, owner)
            )
            if not current or current["revision"] != expected_revision:
                raise DomainError("TASK_REVISION_CHANGED", 409)
        result = request_task_cancellation(db, owner, task_id)
        pending = rows(
            db,
            "WITH RECURSIVE tree(id) AS (SELECT ? UNION SELECT t.id FROM tasks t JOIN tree ON t.parent_task_id=tree.id) SELECT * FROM jobs WHERE kind='task.steer' AND aggregate_id IN (SELECT id FROM tree) AND state='queued'",
            (task_id,),
        )
        for job in pending:
            payload = json.loads(job["payload_json"])
            payload["status"] = "cancelled"
            db.execute(
                "UPDATE jobs SET state='done',payload_json=? WHERE id=?",
                (encoded(payload), job["id"]),
            )
            task = row(
                db,
                "SELECT origin_conversation_id FROM tasks WHERE id=?",
                (job["aggregate_id"],),
            )
            event(
                db,
                task["origin_conversation_id"],
                "task.steer_cancelled",
                {"taskId": job["aggregate_id"], "operationId": job["id"]},
                task_id=job["aggregate_id"],
            )
        return result
