"""Task cancellation propagation and runtime-restart recovery."""

from roami_agent.conversation.activity_events import activity_event as event
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row, rows


class TaskRecoveryMixin:
    async def cancel(self):
        cancelling = await self.db.call(
            lambda db: rows(db, "SELECT * FROM tasks WHERE state='cancelling'")
        )
        for task in cancelling:
            active_jobs = [
                a
                for a in self.active.values()
                if a["task"] == task["id"]
                and (a.get("kind") != "task.verify" or task["id"] in self.verifying)
            ]
            active = next(iter(active_jobs), None)
            if (
                active
                and active.get("kind", "task.run") == "task.run"
                and getattr(self.executor, "can_reconcile", False)
            ):
                attempt = await self.db.call(
                    lambda db, task=task: row(
                        db,
                        "SELECT executor_kind FROM task_attempts WHERE task_id=? ORDER BY attempt_no DESC LIMIT 1",
                        (task["id"],),
                    )
                )
                if attempt and attempt["executor_kind"] == "cli":
                    continue
            if active:
                for item in active_jobs:
                    if not item["handle"].cancelling():
                        item["handle"].cancel()
            else:
                run = await self.db.call(
                    lambda db, task=task: row(
                        db,
                        "SELECT * FROM task_attempts WHERE task_id=? AND task_revision=? ORDER BY attempt_no DESC LIMIT 1",
                        (task["id"], task["revision"]),
                    )
                )
                if run["state"] == "accepted":
                    await self.tasks.report(
                        task["owner_id"],
                        task["id"],
                        run["id"],
                        task["revision"],
                        {
                            "state": "cancelled",
                            "summary": "Cancelled before start",
                            "executionStarted": False,
                        },
                    )
                elif (
                    run["executor_kind"] == "cli"
                    and self.executor
                    and not getattr(self.executor, "can_reconcile", False)
                ):
                    await self.executor.cancel(task, run)

    async def recover(self):
        def write(db):
            for attempt in rows(
                db,
                "SELECT t.id AS task_id,a.id AS run_id FROM tasks t JOIN task_attempts a "
                "ON a.id=(SELECT latest.id FROM task_attempts latest WHERE latest.task_id=t.id "
                "AND latest.task_revision=t.revision ORDER BY latest.attempt_no DESC LIMIT 1) "
                "WHERE t.state IN ('verifying','cancelling') AND a.result_json IS NOT NULL",
            ):
                job = row(
                    db,
                    "SELECT id,state FROM jobs WHERE kind='task.verify' AND aggregate_id=? "
                    "AND json_extract(payload_json,'$.runId')=? ORDER BY rowid DESC LIMIT 1",
                    (attempt["task_id"], attempt["run_id"]),
                )
                if not job:
                    db.execute(
                        "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
                        "VALUES(?,'task.verify',?,?,?,'queued',?)",
                        (
                            identity(),
                            attempt["task_id"],
                            "verify:" + attempt["run_id"],
                            encoded({"runId": attempt["run_id"]}),
                            now_ms(),
                        ),
                    )
                elif job["state"] != "queued":
                    db.execute(
                        "UPDATE jobs SET state='queued',available_ms=? WHERE id=?",
                        (now_ms(), job["id"]),
                    )
            for task in rows(db, "SELECT * FROM tasks WHERE state='cancelling'"):
                run = row(
                    db,
                    "SELECT * FROM task_attempts WHERE task_id=? AND task_revision=? "
                    "ORDER BY attempt_no DESC LIMIT 1",
                    (task["id"], task["revision"]),
                )
                if (
                    not run
                    or run["executor_kind"] != "cli"
                    or not getattr(self.executor, "can_reconcile", False)
                ):
                    continue
                # The native runner survives; discard only its interrupted Python admission job.
                db.execute(
                    "UPDATE jobs SET state='done' WHERE kind='task.run' AND aggregate_id=? "
                    "AND json_extract(payload_json,'$.runId')=? AND state IN ('queued','running')",
                    (task["id"], run["id"]),
                )
            for task in rows(
                db,
                "SELECT * FROM tasks WHERE state IN ('preparing','running') OR "
                "(state='cancelling' AND EXISTS(SELECT 1 FROM task_attempts a WHERE a.task_id=tasks.id "
                "AND a.task_revision=tasks.revision AND a.state IN ('starting','running','unknown') "
                "AND a.result_json IS NULL))",
            ):
                submission = row(
                    db,
                    "SELECT j.id,a.id AS run_id FROM jobs j JOIN task_attempts a "
                    "ON a.id=json_extract(j.payload_json,'$.runId') "
                    "WHERE j.kind='task.run' AND j.aggregate_id=? "
                    "AND j.state IN ('queued','running') "
                    "AND json_extract(j.payload_json,'$.waitingForSession')=1 "
                    "AND a.executor_kind='cli' AND a.task_revision=? AND a.result_json IS NULL",
                    (task["id"], task["revision"]),
                )
                if submission and task["state"] != "cancelling":
                    # The same Go launch key reconciles an admission interrupted by restart.
                    db.execute("UPDATE tasks SET state='queued' WHERE id=?", (task["id"],))
                    db.execute(
                        "UPDATE task_attempts SET state='accepted' WHERE id=?",
                        (submission["run_id"],),
                    )
                    db.execute("UPDATE jobs SET state='queued' WHERE id=?", (submission["id"],))
                    continue
                external = row(
                    db,
                    "SELECT id FROM task_attempts WHERE task_id=? AND task_revision=? AND executor_kind='cli' AND result_json IS NULL",
                    (task["id"], task["revision"]),
                )
                if external and getattr(self.executor, "can_reconcile", False):
                    db.execute(
                        "UPDATE task_attempts SET state='unknown' WHERE id=?", (external["id"],)
                    )
                    db.execute(
                        "UPDATE jobs SET state='done' WHERE kind='task.run' AND aggregate_id=? "
                        "AND json_extract(payload_json,'$.runId')=? AND state IN ('queued','running')",
                        (task["id"], external["id"]),
                    )
                    continue
                db.execute(
                    "UPDATE task_attempts SET state='unknown' WHERE task_id=? AND task_revision=? "
                    "AND state IN ('starting','running')",
                    (task["id"], task["revision"]),
                )
                db.execute("UPDATE tasks SET state='interrupted' WHERE id=?", (task["id"],))
                db.execute(
                    "UPDATE jobs SET state='done' WHERE kind='task.run' AND aggregate_id=? "
                    "AND state IN ('queued','running')",
                    (task["id"],),
                )
                event(
                    db,
                    task["origin_conversation_id"],
                    "task.interrupted",
                    {"taskId": task["id"], "reason": "runtime_restart"},
                    task_id=task["id"],
                )

            db.execute(
                "UPDATE jobs SET state='done' WHERE kind='task.run' AND state='running' "
                "AND EXISTS(SELECT 1 FROM tasks WHERE id=jobs.aggregate_id "
                "AND state IN ('verifying','waiting_user','succeeded','failed','cancelled','interrupted'))"
            )

        await self.db.call(write, write=True)
