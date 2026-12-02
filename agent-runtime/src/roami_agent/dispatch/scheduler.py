"""Durable job scheduling with separate Main and Worker capacity."""

import asyncio
import json
import logging

from roami_agent.dispatch.native_workspace_queue import native_member_binding
from roami_agent.dispatch.workspace_queue import directory_key, occupied_directories
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import now_ms
from roami_agent.storage.database import rows

log = logging.getLogger(__name__)


class Scheduler:
    def __init__(
        self,
        database,
        settings,
        context,
        dispatch,
        mailbox,
        run_turn,
        wakeup,
        active,
        memory_jobs,
        *,
        task_sessions=None,
        swarms=None,
        native_turn_binding=None,
        running_native_turns=None,
        control_jobs=None,
    ):
        self.db, self.settings, self.context, self.dispatch = database, settings, context, dispatch
        self.mailbox, self.run_turn, self.wakeup, self.active = mailbox, run_turn, wakeup, active
        self.active_branches = set()
        self.stopping = False
        self.memory_jobs = memory_jobs
        self.task_sessions = task_sessions
        self.swarms = swarms
        self.native_turn_binding = native_turn_binding
        self.running_native_turns = running_native_turns
        self.control_jobs = control_jobs or {}

    async def run(self):
        while not self.stopping:
            self.wakeup.clear()
            try:
                await self._scan()
                await self.dispatch.cancel()
                await self.memory_jobs.scan()
                if getattr(self.context, "maintenance", None):
                    await self.context.maintenance.scan()
            except (DomainError, OSError):
                log.exception("Agent supervisor iteration failed")
            try:
                await asyncio.wait_for(self.wakeup.wait(), timeout=0.1)
            except TimeoutError:
                pass

    async def _scan(self):
        await self.dispatch.tasks.revisions.advance()
        queued = await self.db.call(
            lambda db: rows(
                db,
                "SELECT j.*,t.branch_id,b.id AS native_branch_id,a.executor_kind,k.target_json,k.intent_json,"
                "CASE WHEN j.kind='turn.run' AND t.trigger_kind='user' AND COALESCE(json_extract(j.payload_json,'$.deferred'),0)=0 "
                "THEN 0 ELSE 1 END AS background_turn FROM jobs j "
                "LEFT JOIN turns t ON j.kind='turn.run' AND t.id=j.aggregate_id "
                "LEFT JOIN task_attempts a ON j.kind='task.run' AND a.id=json_extract(j.payload_json,'$.runId') "
                "LEFT JOIN tasks k ON k.id=a.task_id "
                "LEFT JOIN branches b ON b.id=a.native_branch_id "
                "WHERE j.state='queued' AND (j.kind IN ('turn.run','context.compact','context.maintain','task.run','task.verify','task.close_session','task.yield','swarm.advance','swarm.coordinate','swarm.goal.start','swarm.goal.daily','swarm.inbox.wakeup','memory.daily','memory.extract') "
                "OR j.kind IN (SELECT value FROM json_each(?))) "
                "AND j.available_ms<=? ORDER BY CASE j.kind WHEN 'task.verify' THEN 0 WHEN 'task.close_session' THEN 1 WHEN 'task.yield' THEN 1 "
                "WHEN 'swarm.coordinate' THEN 2 WHEN 'swarm.goal.start' THEN 2 WHEN 'swarm.goal.daily' THEN 2 WHEN 'swarm.inbox.wakeup' THEN 2 "
                # Background turns share the task queue order when a workspace becomes free.
                "WHEN 'turn.run' THEN 2+background_turn WHEN 'task.run' THEN 3 WHEN 'context.compact' THEN 4 WHEN 'memory.daily' THEN 5 ELSE 6 END,"
                "background_turn,j.rowid LIMIT 100",
                (json.dumps(list(self.control_jobs)), now_ms()),
            )
        )
        running = await self.db.call(
            lambda db: rows(
                db,
                "SELECT t.id,t.target_json,t.intent_json,a.executor_kind FROM tasks t "
                "JOIN task_attempts a ON a.task_id=t.id AND a.task_revision=t.revision "
                "WHERE t.state IN ('preparing','running','cancelling')",
            )
        )

        def native_directories(db):
            for job in queued:
                binding = None
                if job["kind"] == "task.run":
                    binding = native_member_binding(db, job["aggregate_id"])
                elif job["kind"] == "turn.run" and self.native_turn_binding is not None:
                    binding = self.native_turn_binding(db, job["aggregate_id"])
                if binding is not None:
                    job["native_binding_json"] = binding
            for task in running:
                binding = native_member_binding(db, task["id"])
                if binding is not None:
                    task["native_binding_json"] = binding
            return self.running_native_turns(db) if self.running_native_turns is not None else []

        native_mains = await self.db.call(native_directories)
        external_running = sum(task["executor_kind"] == "cli" for task in running)
        occupied, preparing = occupied_directories([*running, *native_mains], self.active)
        for job in queued:
            if getattr(self.settings, "updating", False):
                return
            if job["id"] in self.active:
                continue
            memory_job = job["kind"].startswith("memory.") or job["kind"] == "context.maintain"
            if memory_job and any(item.get("memory") for item in self.active.values()):
                continue
            group = (
                job["kind"]
                if job["kind"] in self.control_jobs
                else "control"
                if job["kind"]
                in {
                    "task.close_session",
                    "task.yield",
                    "swarm.coordinate",
                    "swarm.goal.start",
                    "swarm.goal.daily",
                    "swarm.inbox.wakeup",
                }
                else "main"
                if job["kind"] == "turn.run"
                else "worker"
            )
            capacity = (
                1
                if group == "control" or group in self.control_jobs
                else self.settings.main_concurrency
                if group == "main"
                else self.settings.workers
            )
            if sum(v["group"] == group for v in self.active.values()) >= capacity:
                continue
            task_run = job["kind"] == "task.run"
            native_main = job["kind"] == "turn.run" and job.get("native_binding_json") is not None
            workspace_job = task_run or native_main
            directory = directory_key(job) if workspace_job else None
            if workspace_job and (preparing or (directory is not None and directory in occupied)):
                continue
            if job.get("executor_kind") == "cli" and external_running >= self.settings.workers:
                continue
            branch = job.get("branch_id") or job.get("native_branch_id")
            if job["kind"] == "context.compact":
                branch = json.loads(job["payload_json"])["branchId"]
            if branch and branch in self.active_branches:
                continue
            if branch:
                self.active_branches.add(branch)
            if workspace_job:
                if directory is None:
                    preparing = True
                else:
                    occupied.add(directory)
            if job.get("executor_kind") == "cli":
                external_running += 1
            handle = asyncio.create_task(self._job(job), name="agent-job-" + job["id"])
            self.active[job["id"]] = {
                "handle": handle,
                "group": group,
                "branch": branch,
                "task": job["aggregate_id"] if job["kind"] in {"task.run", "task.verify"} else None,
                "kind": job["kind"],
                "memory": memory_job,
                "directory": directory,
                "native_main": native_main,
            }
            handle.add_done_callback(lambda _, key=job["id"]: self._finished(key))

    def _finished(self, key):
        item = self.active.pop(key, None)
        if item and item["branch"]:
            self.active_branches.discard(item["branch"])
        self.wakeup.set()

    async def _job(self, job):
        if handler := self.control_jobs.get(job["kind"]):
            try:
                await handler(job)
            except Exception:
                log.exception("Registered control job could not be reconciled: %s", job["id"])
            return
        try:
            if job["kind"] == "task.yield":
                from roami_agent.dispatch.swarm_member_yield import advance

                await self.db.call(lambda db: advance(db, job["id"]), write=True)
                return
            if job["kind"] == "swarm.inbox.wakeup":
                from roami_agent.storage.swarm_inbox_wakeup import advance

                await self.db.call(lambda db: advance(db, job["id"]), write=True)
                return
            if job["kind"] == "swarm.goal.daily":
                from roami_agent.storage.swarm_daily_goal import advance

                await self.db.call(lambda db: advance(db, job["id"]), write=True)
                return
            if job["kind"] == "swarm.goal.start":
                from roami_agent.storage.swarm_goal_start import advance

                await self.db.call(lambda db: advance(db, job["id"]), write=True)
                return
            if job["kind"] == "swarm.coordinate":
                from roami_agent.storage.swarm_completion_bridge import advance

                await self.db.call(lambda db: advance(db, job["id"]), write=True)
                return
            if job["kind"] == "swarm.advance":
                await self.swarms.advance(job)
                return
            if job["kind"] == "task.close_session":
                await self.task_sessions.advance(job)
                return
            if job["kind"].startswith("memory."):
                await self.memory_jobs.run(job)
                return
            if job["kind"] == "context.compact":
                await self.context.run(job["id"])
                return
            if job["kind"] == "context.maintain":
                await self.context.maintenance.run(job["id"])
                return
            if job["kind"] == "turn.run":
                turn = await self.mailbox.claim(job)
                if turn:
                    await self.run_turn(
                        turn, "main", completion=json.loads(job["payload_json"]).get("completion")
                    )
            elif job["kind"] == "task.run":
                await self.dispatch.run(job)
            elif job["kind"] == "task.verify":
                await self.dispatch.verify(job)
            await self.db.call(
                lambda db: db.execute(
                    "UPDATE jobs SET state='done' WHERE id=? AND state='running'", (job["id"],)
                ),
                write=True,
            )
        except asyncio.CancelledError:
            await self.db.call(
                lambda db: db.execute(
                    "UPDATE jobs SET state='failed' WHERE id=? AND state='running'", (job["id"],)
                ),
                write=True,
            )
            raise
        except Exception:
            # Every admitted job must have a durable terminal outcome, including programming failures.
            log.exception("Agent job failed: %s", job["id"])
            await self.db.call(
                lambda db: db.execute("UPDATE jobs SET state='failed' WHERE id=?", (job["id"],)),
                write=True,
            )
