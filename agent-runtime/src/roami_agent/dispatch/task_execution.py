"""Task admission, budget charging, execution dispatch, and deferral."""

import asyncio
import json

import httpx

from roami_agent.conversation.activity_events import activity_event as event
from roami_agent.protocol.errors import DomainError, ToolPreflightError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_coordination_tasks import assert_dispatch_authorized


class TaskExecutionMixin:
    async def charge_budget(self, task_id):
        def write(db):
            task = row(db, "SELECT * FROM tasks WHERE id=?", (task_id,))
            current = task
            while current:
                budget = json.loads(current["budget_json"])
                budget["usedSteps"] = budget.get("usedSteps", 0) + 1
                if (budget.get("maxTurns") and budget["usedSteps"] > budget["maxTurns"]) or (
                    budget.get("deadlineMs") and now_ms() >= budget["deadlineMs"]
                ):
                    raise DomainError("TASK_BUDGET_EXCEEDED")
                if current["state"] == "cancelling":
                    raise DomainError("TASK_CANCELLING")
                db.execute(
                    "UPDATE tasks SET budget_json=? WHERE id=?", (encoded(budget), current["id"])
                )
                current = (
                    row(db, "SELECT * FROM tasks WHERE id=?", (current["parent_task_id"],))
                    if current["parent_task_id"]
                    else None
                )

        await self.db.call(write, write=True)

    async def run(self, job):
        def start(db):
            task = row(db, "SELECT * FROM tasks WHERE id=?", (job["aggregate_id"],))
            run = row(
                db,
                "SELECT * FROM task_attempts WHERE id=?",
                (json.loads(job["payload_json"])["runId"],),
            )
            if task["state"] != "queued" or run["state"] != "accepted":
                db.execute("UPDATE jobs SET state='done' WHERE id=?", (job["id"],))
                return None
            from roami_agent.storage.swarm_work_pause import task_paused

            if task_paused(db, task):
                db.execute(
                    "UPDATE jobs SET available_ms=? WHERE id=?", (now_ms() + 1000, job["id"])
                )
                return None
            try:
                assert_dispatch_authorized(db, task, run)
            except ToolPreflightError as exc:
                if exc.code == "SWARM_COORDINATION_PAUSED":
                    db.execute(
                        "UPDATE jobs SET available_ms=? WHERE id=?", (now_ms() + 1000, job["id"])
                    )
                    return None
            db.execute(
                "UPDATE jobs SET state='running',attempts=attempts+1 WHERE id=?", (job["id"],)
            )
            preparing = (
                run["executor_kind"] == "cli" and getattr(self.executor, "can_reconcile", False)
            ) or (
                run["executor_kind"] == "native"
                and getattr(self.native_executor, "requires_workspace", lambda task: False)(task)
            )
            db.execute(
                "UPDATE tasks SET state=?,updated_ms=? WHERE id=?",
                ("preparing" if preparing else "running", now_ms(), task["id"]),
            )
            started_ms = run["started_ms"] or now_ms()
            db.execute(
                "UPDATE task_attempts SET state=?,started_ms=? WHERE id=?",
                ("starting" if preparing else "running", started_ms, run["id"]),
            )
            run = dict(run, started_ms=started_ms)
            turn = None
            if run["executor_kind"] == "native":
                b = row(db, "SELECT * FROM branches WHERE id=?", (run["native_branch_id"],))
                tid = identity()
                db.execute(
                    "INSERT INTO turns(id,conversation_id,branch_id,trigger_kind,state,created_ms) VALUES(?,?,?,'user','running',?)",
                    (tid, b["conversation_id"], b["id"], now_ms()),
                )
                db.execute(
                    "UPDATE messages SET turn_id=? WHERE branch_id=? AND turn_id IS NULL",
                    (tid, b["id"]),
                )
                turn = dict(
                    row(db, "SELECT * FROM turns WHERE id=?", (tid,)), owner_id=task["owner_id"]
                )
            if not json.loads(job["payload_json"]).get("waitingForSession"):
                event(
                    db,
                    task["origin_conversation_id"],
                    "task.preparing" if preparing else "task.started",
                    {
                        "taskId": task["id"],
                        "runId": run["id"],
                        "nativeTurnId": turn["id"] if turn else None,
                    },
                    task_id=task["id"],
                    turn_id=turn["id"] if turn else None,
                )
            return task, run, turn

        starting = asyncio.create_task(self.db.call(start, write=True))
        task = run = turn = None
        try:
            started = await asyncio.shield(starting)
            if not started:
                return
            task, run, turn = started
            forgotten = await self.db.call(
                lambda db: row(
                    db,
                    "SELECT 1 FROM context_omissions WHERE owner_id=? AND message_id=?",
                    (task["owner_id"], task["origin_message_id"]),
                )
            )
            if forgotten:
                if turn:
                    await self.db.call(
                        lambda db: db.execute(
                            "UPDATE turns SET state='failed',finished_ms=? WHERE id=?",
                            (now_ms(), turn["id"]),
                        ),
                        write=True,
                    )
                raise DomainError("TASK_SOURCE_FORGOTTEN")
            from roami_agent.storage.swarm_repository import dependency_ready

            admitted = await self.db.call(
                lambda db: all(
                    dependency_ready(db, dep)
                    for dep in rows(
                        db,
                        "SELECT d.* FROM swarm_dependencies d JOIN swarm_work_items w ON w.id=d.work_id WHERE w.task_id=?",
                        (task["id"],),
                    )
                )
            )
            if not admitted:
                raise DomainError("SWARM_DEPENDENCY_NOT_VERIFIED")
            await self.db.call(lambda db: assert_dispatch_authorized(db, task, run))
            if turn:
                result = await self.native_executor.run(task, run, turn=turn)
            elif self.executor:
                if not json.loads(job["payload_json"]).get("waitingForSession"):
                    await self.charge_budget(task["id"])
                result = await self.executor.run(task, run)
                if result is None:  # External TUI is alive; report arrives via the CLI callback.
                    return
            else:
                raise DomainError("EXTERNAL_EXECUTOR_NOT_CONFIGURED")
        except asyncio.CancelledError:
            if not self.stopping:
                await self._settle(self._finish_cancellation(starting, task, run, turn))
            raise
        except (DomainError, OSError, ValueError, httpx.HTTPError, TimeoutError) as exc:
            if task is None:
                raise
            await self._settle(self._finish_failure(task, run, turn, job, exc))
            return
        await self.tasks.report(task["owner_id"], task["id"], run["id"], task["revision"], result)

    async def defer_coordination(self, task, run, job):
        def write(db):
            current = row(db, "SELECT state,revision FROM tasks WHERE id=?", (task["id"],))
            if current["revision"] != run["task_revision"] or current["state"] not in {
                "preparing",
                "running",
            }:
                return False
            db.execute("UPDATE tasks SET state='queued' WHERE id=?", (task["id"],))
            db.execute(
                "UPDATE task_attempts SET state='accepted' WHERE id=? AND result_json IS NULL",
                (run["id"],),
            )
            db.execute(
                "UPDATE jobs SET state='queued',available_ms=? WHERE id=?",
                (now_ms() + 1000, job["id"]),
            )
            return True

        return await self.db.call(write, write=True)

    async def defer_session_submission(self, task, run, job):
        def write(db):
            current = row(db, "SELECT * FROM tasks WHERE id=?", (task["id"],))
            if current["revision"] != run["task_revision"] or current["state"] not in {
                "preparing",
                "running",
            }:
                return False
            pending = row(db, "SELECT * FROM jobs WHERE id=?", (job["id"],))
            payload = json.loads(pending["payload_json"])
            first = not payload.get("waitingForSession")
            payload["waitingForSession"] = True
            delay = min(30_000, 1000 * 2 ** min(pending["attempts"] - 1, 5))
            db.execute(
                "UPDATE jobs SET state='queued',payload_json=?,available_ms=? WHERE id=?",
                (encoded(payload), now_ms() + delay, job["id"]),
            )
            db.execute("UPDATE tasks SET state='queued' WHERE id=?", (task["id"],))
            db.execute(
                "UPDATE task_attempts SET state='accepted' WHERE id=? AND result_json IS NULL",
                (run["id"],),
            )
            if first:
                event(
                    db,
                    task["origin_conversation_id"],
                    "task.activity",
                    {"taskId": task["id"], "runId": run["id"]},
                    task_id=task["id"],
                )
            return True

        return await self.db.call(write, write=True)

    async def end_prepared_turn(self, turn, state, code):
        if turn is None:
            return

        def write(db):
            changed = db.execute(
                "UPDATE turns SET state=?,finished_ms=? WHERE id=? AND state='running'",
                (state, now_ms(), turn["id"]),
            )
            if changed.rowcount:
                event(
                    db,
                    turn["conversation_id"],
                    "turn." + state,
                    {"turnId": turn["id"], "error": code},
                    turn_id=turn["id"],
                )

        await self.db.call(write, write=True)
