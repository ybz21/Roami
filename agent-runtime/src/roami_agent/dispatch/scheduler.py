"""Durable job scheduling with separate Main and Worker capacity."""

import asyncio
import json
import logging
import sqlite3

from roami_agent.dispatch.native_workspace_queue import native_member_binding
from roami_agent.dispatch.supervision import failure_delay
from roami_agent.dispatch.turn_watchdog import run_turn as run_supervised_turn
from roami_agent.dispatch.workspace_queue import (
    directory_key,
    isolated_new_session_task,
    workspace_activity,
    workspace_block_reason,
)
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.replies.notifications import Notifications
from roami_agent.storage import swarm_goal_pulse as pulse
from roami_agent.storage import workspace_reservations as leases
from roami_agent.storage.database import rows
from roami_agent.storage.swarm_recovery_watchdog import TASK_QUEUE_SLA_MS, scan_task_queue
from roami_agent.storage.swarm_work_pause import task_paused

log = logging.getLogger(__name__)
LEASE_MS = leases.LEASE_MS
CONTROL_KINDS = {
    "task.close_session",
    "task.yield",
    "swarm.coordinate",
    "swarm.goal.start",
    "swarm.goal.wake",
    "swarm.inbox.wakeup",
}
WORKER_KINDS = {
    "context.compact",
    "context.maintain",
    "task.run",
    "task.verify",
    "swarm.advance",
    "memory.daily",
    "memory.extract",
}
PAGE_SIZE = 100
PAGES_PER_SCAN = 4
FIRST_CANDIDATE = (-1, -1, 0)
RETRYABLE_RUNNING = {
    "swarm.advance",
    "task.verify",
    "context.compact",
    "context.maintain",
    "memory.daily",
    "memory.extract",
}


def standalone_native_task(task):
    if not task.get("intent_json") or task.get("executor_kind") != "native":
        return False
    try:
        return bool(json.loads(task["intent_json"]).get("standalone"))
    except (ValueError, TypeError):
        return False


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
        check_schedule_trigger=None,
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
        self.check_schedule_trigger = check_schedule_trigger
        self.preflight = None
        self.lease_owner = identity()
        self.leased_jobs = {}
        self.reservation_fences = {}
        self.failed_job_retries = {}
        self.candidate_position = FIRST_CANDIDATE
        self.renew_after_ms = 0
        self.queue_check_after_ms = 0

    async def recover_leases(self):
        # Database.open holds the exclusive runtime lock for this database.
        def recover(db):
            db.execute(
                "UPDATE jobs SET lease_owner=NULL,lease_until_ms=NULL WHERE lease_owner IS NOT NULL"
            )
            pulse.recover(db, now_ms())

        await self.db.call(recover, write=True)

    async def _renew_leases(self):
        stamp = now_ms()
        if self.leased_jobs and stamp >= self.renew_after_ms:
            leases_to_renew = [
                (stamp + LEASE_MS, key, self.lease_owner, epoch)
                for key, epoch in self.leased_jobs.items()
            ]
            fences = tuple(self.reservation_fences.values())

            def renew(db):
                db.executemany(
                    "UPDATE jobs SET lease_until_ms=? WHERE id=? AND lease_owner=? AND lease_epoch=?",
                    leases_to_renew,
                )
                return {fence for fence in fences if not leases.renew(db, fence, stamp)}

            lost = await self.db.call(renew, write=True)
            for key, fence in tuple(self.reservation_fences.items()):
                if fence in lost and key in self.active:
                    self.active[key]["handle"].cancel()
            self.renew_after_ms = stamp + LEASE_MS // 3

    async def run(self):
        delay = 0
        while not self.stopping:
            self.wakeup.clear()
            try:
                await self._renew_leases()
                await self._scan()
                await self.dispatch.cancel()
                await self.memory_jobs.scan()
                if getattr(self.context, "maintenance", None):
                    await self.context.maintenance.scan()
            except Exception:  # noqa: BLE001 — background supervision boundary
                delay = failure_delay(log, "Agent supervisor iteration", delay, 0.1)
                await asyncio.sleep(delay)
                continue
            delay = 0
            try:
                await asyncio.wait_for(self.wakeup.wait(), timeout=0.1)
            except TimeoutError:
                pass

    async def _scan(self):
        await self.dispatch.tasks.revisions.advance()
        running = await self.db.call(
            lambda db: rows(
                db,
                "SELECT t.id,t.origin_conversation_id AS conversation_id,t.target_json,t.intent_json,"
                "a.executor_kind,a.state AS attempt_state FROM tasks t "
                "JOIN task_attempts a ON a.task_id=t.id AND a.task_revision=t.revision "
                "WHERE t.state IN ('preparing','running','cancelling')",
            )
        )

        def native_directories(db):
            for task in running:
                binding = native_member_binding(db, task["id"])
                if binding is not None:
                    task["native_binding_json"] = binding
            return self.running_native_turns(db) if self.running_native_turns is not None else []

        native_mains = await self.db.call(native_directories)
        external_running = sum(
            task["executor_kind"] == "cli" and task.get("attempt_state") != "unknown"
            for task in running
        )
        stamp = now_ms()
        reservations = await self.active_workspace_reservations(
            [
                task
                for task in running
                if not standalone_native_task(task) and not isolated_new_session_task(task)
            ],
            native_mains,
            stamp,
        )
        if stamp >= self.queue_check_after_ms:
            await self._diagnose_task_queue(stamp, reservations, running)
            self.queue_check_after_ms = stamp + 30_000
        occupied = reservations.keys() - {leases.PREPARING}
        preparing = leases.PREPARING in reservations
        async for job in self._candidates():
            if getattr(self.settings, "updating", False):
                return
            if job["id"] in self.active:
                continue
            memory_job = job["kind"].startswith("memory.") or job["kind"] == "context.maintain"
            job_cid = job.get("conversation_id")
            if memory_job and any(
                item.get("memory")
                and (not job_cid or not item.get("conversation") or item["conversation"] == job_cid)
                for item in self.active.values()
            ):
                continue
            if job["kind"] == "swarm.advance" and any(
                item["kind"] == "swarm.advance" and item["aggregate"] == job["aggregate_id"]
                for item in self.active.values()
            ):
                continue
            standalone = job["kind"] == "task.run" and standalone_native_task(job)
            group = "standalone" if standalone else self._group(job["kind"])
            capacity = self._capacity(group)
            if sum(v["group"] == group for v in self.active.values()) >= capacity:
                continue
            task_run = job["kind"] == "task.run"
            isolated_session = task_run and isolated_new_session_task(job)
            native_main = job["kind"] == "turn.run" and job.get("native_binding_json") is not None
            workspace_job = (
                (task_run and not standalone and not isolated_session)
                or native_main
                or job.get("approval_resume")
            )
            directory = directory_key(job) if workspace_job else None
            digest = leases.directory_digest(directory)
            if workspace_job and workspace_block_reason(
                digest, preparing=preparing, occupied=occupied
            ):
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
                    occupied.add(digest)
            if job.get("executor_kind") == "cli":
                external_running += 1
            if workspace_job:
                job["workspace_digest"] = digest
            handle = asyncio.create_task(self._job(job), name="agent-job-" + job["id"])
            self.active[job["id"]] = {
                "handle": handle,
                "group": group,
                "branch": branch,
                "task": job["aggregate_id"] if job["kind"] in {"task.run", "task.verify"} else None,
                "kind": job["kind"],
                "aggregate": job["aggregate_id"],
                "conversation": job.get("conversation_id"),
                "memory": memory_job,
                "directory": directory,
                "native_main": native_main,
            }
            handle.add_done_callback(lambda _, key=job["id"]: self._finished(key))

    async def active_workspace_reservations(self, running, native_mains, stamp):
        resolved = {task["id"]: directory_key(task) for task in running}
        preparing = [
            (job_id, leases.directory_digest(directory), fence)
            for job_id, fence in self.reservation_fences.items()
            if (item := self.active.get(job_id))
            and item["directory"] is None
            and (directory := resolved.get(item["task"])) is not None
        ]
        if preparing:

            def promote(db):
                return [
                    job_id
                    for job_id, digest, fence in preparing
                    if leases.resolve(db, fence, digest, stamp)
                ]

            for job_id in await self.db.call(promote, write=True):
                if item := self.active.get(job_id):
                    item["directory"] = resolved[item["task"]]
        reservations = {}

        def add(digest, blocker):
            reservations.setdefault(digest, {})[blocker["kind"], blocker["aggregateId"]] = blocker

        for saved in await self.db.call(lambda db: leases.read(db, stamp)):
            add(
                saved["directory_digest"],
                {
                    "kind": saved["holder_kind"],
                    "aggregateId": saved["holder_id"],
                    "conversationId": saved["conversation_id"],
                },
            )
        # Older and externally reconciled runs can outlive their scheduler lease.
        for directory, blocker in workspace_activity(
            [*running, *(dict(turn, kind="turn.run") for turn in native_mains)], self.active
        ):
            add(leases.directory_digest(directory), blocker)
        return reservations

    async def _diagnose_task_queue(self, stamp, reservations, running):
        workers = self.settings.workers
        active_workers = [
            {"kind": item["kind"]} for item in self.active.values() if item["group"] == "worker"
        ]
        external_jobs = [
            {"kind": "task.run"}
            for task in running
            if task["executor_kind"] == "cli" and task.get("attempt_state") != "unknown"
        ]
        branches = {
            item["branch"]: {"kind": item["kind"]}
            for item in self.active.values()
            if item["branch"]
        }

        def visible_blockers(items, cid):
            return [
                {k: v for k, v in item.items() if k != "conversationId"}
                if item["kind"] == "turn.run" and item["conversationId"] == cid
                else {"kind": item["kind"]}
                for item in items
            ]

        def blockers(db, job):
            job["native_binding_json"] = native_member_binding(db, job["task_id"])
            directory = directory_key(job)
            if task_paused(db, {**job, "id": job["task_id"]}):
                return {"reason": "task_paused"}
            if getattr(self.settings, "updating", False):
                return {"reason": "configuration_update"}
            if job["lease_until_ms"] and job["lease_until_ms"] > stamp and job["lease_owner"]:
                return {"reason": "job_lease", "leaseUntilMs": job["lease_until_ms"]}
            cid = job["origin_conversation_id"]
            digest = leases.directory_digest(directory)
            occupied_keys = reservations.keys() - {leases.PREPARING}
            block_reason = (
                None
                if isolated_new_session_task(job)
                else workspace_block_reason(
                    digest,
                    preparing=leases.PREPARING in reservations,
                    occupied=occupied_keys,
                )
            )
            if block_reason == "workspace_occupied":
                blocked = reservations.get(digest) if digest else None
                if blocked:
                    return {
                        "reason": "workspace_occupied",
                        "directoryDigest": digest,
                        "blockers": visible_blockers(blocked.values(), cid),
                    }
                occupied_blockers = [
                    blocker
                    for key, holders in reservations.items()
                    if key != leases.PREPARING
                    for blocker in holders.values()
                ]
                return {
                    "reason": "workspace_occupied",
                    "blockers": visible_blockers(occupied_blockers, cid),
                }
            if block_reason == "workspace_preparing":
                return {
                    "reason": "workspace_preparing",
                    "blockers": visible_blockers(reservations[leases.PREPARING].values(), cid),
                }
            if len(active_workers) >= workers:
                return {"reason": "concurrency", "group": "worker", "blockers": active_workers}
            if job["executor_kind"] == "cli" and len(external_jobs) >= workers:
                return {"reason": "concurrency", "group": "external", "blockers": external_jobs}
            if branch := branches.get(job["native_branch_id"]):
                return {"reason": "branch_occupied", "blockers": [branch]}
            return {"reason": "awaiting_scheduler_admission"}

        def notify(db, job):
            Notifications.publish_system_in_transaction(
                db,
                job["owner_id"],
                job["origin_conversation_id"],
                notice_code="TASK_QUEUE_STARVATION",
                source="task_queue_watchdog",
                dedupe_key=job["id"],
                priority="attention",
            )

        alerts = await self.db.call(
            lambda db: scan_task_queue(db, stamp, blockers, notify), write=True
        )
        for alert in alerts:
            log.warning("Task queue admission SLA exceeded: %s", alert)

    def _group(self, kind):
        if kind in CONTROL_KINDS or kind in self.control_jobs:
            return kind
        return "main" if kind == "turn.run" else "worker"

    def _capacity(self, group):
        if group == "main":
            return self.settings.main_concurrency
        if group == "standalone":
            return 64
        return self.settings.workers if group == "worker" else 1

    async def _candidates(self):
        last = self.candidate_position
        stamp = now_ms()
        kinds = CONTROL_KINDS | WORKER_KINDS | self.control_jobs.keys() | {"turn.run"}
        for key, due in list(self.failed_job_retries.items()):
            if due <= stamp:
                del self.failed_job_retries[key]

        def page(db, eligible, after):
            queued = rows(
                db,
                "WITH ready AS (SELECT j.*,j.rowid AS position,t.branch_id,b.id AS native_branch_id,"
                "a.executor_kind,k.target_json,k.intent_json,k.updated_ms AS task_updated_ms,"
                "COALESCE(t.conversation_id,k.origin_conversation_id,"
                "json_extract(j.payload_json,'$.conversationId')) AS conversation_id,"
                "CASE WHEN j.kind='turn.run' AND t.trigger_kind='user' "
                "AND COALESCE(json_extract(j.payload_json,'$.deferred'),0)=0 "
                "THEN 0 ELSE 1 END AS background_turn FROM jobs j "
                "LEFT JOIN turns t ON j.kind='turn.run' AND t.id=j.aggregate_id "
                "LEFT JOIN task_attempts a ON j.kind='task.run' AND a.id=json_extract(j.payload_json,'$.runId') "
                "LEFT JOIN tasks k ON k.id=a.task_id LEFT JOIN branches b ON b.id=a.native_branch_id "
                "WHERE j.state='queued' AND j.kind IN (SELECT value FROM json_each(?)) "
                "AND j.id NOT IN (SELECT value FROM json_each(?)) "
                "AND j.available_ms<=? AND (j.lease_owner IS NULL OR j.lease_until_ms<=?)), "
                "ranked AS (SELECT *,CASE WHEN kind='task.run' AND attempts=0 "
                "AND MIN(available_ms,task_updated_ms)<=? THEN 1 "
                "ELSE CASE kind WHEN 'task.verify' THEN 0 WHEN 'task.close_session' THEN 1 "
                "WHEN 'task.yield' THEN 1 WHEN 'swarm.coordinate' THEN 2 WHEN 'swarm.goal.start' THEN 2 "
                "WHEN 'swarm.goal.wake' THEN 2 WHEN 'swarm.goal.pulse' THEN 2 WHEN 'swarm.inbox.wakeup' THEN 2 "
                "WHEN 'turn.run' THEN 2+background_turn WHEN 'task.run' THEN 3 "
                "WHEN 'context.compact' THEN 4 WHEN 'memory.daily' THEN 5 ELSE 6 END END AS priority FROM ready) "
                "SELECT * FROM ranked WHERE (priority,background_turn,position)>(?,?,?) "
                "ORDER BY priority,background_turn,position LIMIT ?",
                (
                    json.dumps(eligible),
                    json.dumps(list(self.failed_job_retries)),
                    stamp,
                    stamp,
                    stamp - TASK_QUEUE_SLA_MS,
                    *after,
                    PAGE_SIZE,
                ),
            )
            for job in queued:
                binding = None
                if job["kind"] == "task.run":
                    binding = native_member_binding(db, job["aggregate_id"])
                elif job["kind"] == "turn.run":
                    if "approvalResume" in json.loads(job["payload_json"]):
                        job["approval_resume"] = True
                    if self.native_turn_binding is not None:
                        binding = self.native_turn_binding(db, job["aggregate_id"])
                if binding is not None:
                    job["native_binding_json"] = binding
            return queued

        for _ in range(PAGES_PER_SCAN):
            occupied = {}
            for item in self.active.values():
                group = item["group"]
                occupied[group] = occupied.get(group, 0) + 1
            eligible = [
                kind
                for kind in kinds
                if occupied.get(group := self._group(kind), 0) < self._capacity(group)
                or (
                    kind == "task.run"
                    and occupied.get("standalone", 0) < self._capacity("standalone")
                )
            ]
            if not eligible:
                self.candidate_position = FIRST_CANDIDATE
                return
            queued = await self.db.call(
                lambda db, eligible=eligible, last=last: page(db, eligible, last)
            )
            for job in queued:
                yield job
            if len(queued) < PAGE_SIZE:
                self.candidate_position = FIRST_CANDIDATE
                return
            last = tuple(queued[-1][key] for key in ("priority", "background_turn", "position"))
        self.candidate_position = last

    def _finished(self, key):
        item = self.active.pop(key, None)
        if item and item["branch"]:
            self.active_branches.discard(item["branch"])
        self.wakeup.set()

    async def _job(self, job):
        workspace_digest = job.get("workspace_digest")
        key = job["id"]
        epoch = job["lease_epoch"] + 1
        fence = f"{self.lease_owner}:{key}:{epoch}" if workspace_digest is not None else None

        def claim(db):
            stamp = now_ms()
            if fence and not leases.claim(
                db,
                workspace_digest,
                job["kind"],
                job["aggregate_id"],
                job.get("conversation_id"),
                fence,
                stamp,
            ):
                return False
            claimed = db.execute(
                "UPDATE jobs SET lease_owner=?,lease_until_ms=?,lease_epoch=? "
                "WHERE id=? AND state='queued' AND lease_epoch=? "
                "AND (lease_owner IS NULL OR lease_until_ms<=?)",
                (self.lease_owner, stamp + LEASE_MS, epoch, key, epoch - 1, stamp),
            ).rowcount
            if fence and not claimed:
                leases.release(db, fence)
            return claimed

        def release(db):
            if fence:
                leases.release(db, fence)
            db.execute(
                "UPDATE jobs SET lease_owner=NULL,lease_until_ms=NULL "
                "WHERE id=? AND lease_owner=? AND lease_epoch=?",
                (key, self.lease_owner, epoch),
            )

        claiming = None
        claimed = False
        delay = 0
        try:
            while not self.stopping:
                claiming = asyncio.create_task(self.db.call(claim, write=True))
                try:
                    claimed = await asyncio.shield(claiming)
                except Exception:  # noqa: BLE001 — admission supervision boundary
                    claiming = None
                    delay = failure_delay(log, f"Agent job lease admission {key}", delay, 0.1)
                    await asyncio.sleep(delay)
                else:
                    break
            if claimed:
                self.leased_jobs[key] = epoch
                if fence:
                    self.reservation_fences[key] = fence
                await self._execute_job(job)
        except asyncio.CancelledError:
            if claiming is not None and not claimed:
                # The writer can commit admission after its caller was cancelled.
                try:
                    claimed = await asyncio.shield(claiming)
                except Exception:
                    log.exception("Could not settle agent job admission: %s", key)
            raise
        except Exception as exc:
            log.exception("Agent job failed: %s (%s)", key, job["kind"])
            if claimed:
                try:
                    await self.db.call(
                        lambda db, error=exc: self._record_failure(
                            db, key, epoch, job["kind"], error
                        ),
                        write=True,
                    )
                except Exception:
                    log.exception("Could not persist agent job failure: %s", key)
                    self.failed_job_retries[key] = now_ms() + self._retry_delay(epoch)
        finally:
            if claimed:
                if self.leased_jobs.get(key) == epoch:
                    del self.leased_jobs[key]
                self.reservation_fences.pop(key, None)
                try:
                    await self.db.call(release, write=True)
                except Exception:
                    log.exception("Could not release agent job lease: %s", key)

    def _record_failure(self, db, key, epoch, kind, exc):
        transient = isinstance(exc, sqlite3.OperationalError) or (
            isinstance(exc, DomainError) and exc.status >= 500
        )
        retry_queued = (
            transient or kind in self.control_jobs or kind in {"swarm.coordinate", "task.verify"}
        )
        retry_running = kind == "task.verify" or (transient and kind in RETRYABLE_RUNNING)
        db.execute(
            "UPDATE jobs SET state=CASE WHEN (state='queued' AND ?) OR (state='running' AND ?) "
            "THEN 'queued' ELSE 'failed' END, available_ms=? "
            "WHERE id=? AND lease_owner=? AND lease_epoch=? AND state IN ('queued','running')",
            (
                retry_queued,
                retry_running,
                now_ms() + self._retry_delay(epoch),
                key,
                self.lease_owner,
                epoch,
            ),
        )

    @staticmethod
    def _retry_delay(epoch):
        return 1000 * 2 ** min(epoch - 1, 6)

    async def _scheduled_wake(self, job):
        from roami_agent.dispatch.preflight_gate import EVIDENCE_PENDING, RETRYABLE
        from roami_agent.dispatch.scheduled_health import (
            scheduled_admission_blocked,
            scheduled_admission_failed,
        )
        from roami_agent.storage.swarm_delegations import current_delegation
        from roami_agent.storage.swarm_schedule_trigger import advance, check

        def finish(db, code=None, fence=None):
            return advance(
                db,
                job["id"],
                check_trigger=self.check_schedule_trigger,
                on_failure=scheduled_admission_failed,
                on_blocked=scheduled_admission_blocked,
                preflight=(code, fence, code != EVIDENCE_PENDING and code not in RETRYABLE)
                if fence
                else None,
            )

        if self.preflight:
            payload = json.loads(job["payload_json"])
            marker = payload["scheduleTrigger"]
            owner, sid = payload["ownerId"], payload["swarmId"]

            def select(db):
                try:
                    goal = current_delegation(db, owner, sid, marker["delegationId"])
                except DomainError as exc:
                    if exc.status >= 500:
                        raise
                    return None
                if check(db, payload, goal, self.check_schedule_trigger):
                    return None
                return pulse.breaker_open(db, marker["delegationId"], due_only=True)

            if (selected := await self.db.call(select)) is not None:
                await self.preflight.run(
                    owner,
                    sid,
                    dispatch=finish,
                    observe=selected,
                )
                return
        await self.db.call(finish, write=True)

    async def _execute_job(self, job):
        if handler := self.control_jobs.get(job["kind"]):
            await handler(job)

            # A handler may decline admission and leave the job immediately runnable.
            def still_due(db):
                return (
                    db.execute(
                        "SELECT 1 FROM jobs WHERE id=? AND state='queued' AND available_ms<=?",
                        (job["id"], now_ms()),
                    ).fetchone()
                    is not None
                )

            if await self.db.call(still_due):
                await self.db.call(
                    lambda db: db.execute(
                        "UPDATE jobs SET available_ms=? WHERE id=? AND state='queued' AND available_ms<=?",
                        (now_ms() + self._retry_delay(job["lease_epoch"] + 1), job["id"], now_ms()),
                    ),
                    write=True,
                )
            return
        if job["kind"] == "task.yield":
            from roami_agent.dispatch.swarm_member_yield import advance

            await self.db.call(lambda db: advance(db, job["id"]), write=True)
            return
        if job["kind"] == "swarm.inbox.wakeup":
            from roami_agent.storage.swarm_inbox_wakeup import advance

            await self.db.call(lambda db: advance(db, job["id"]), write=True)
            return
        if job["kind"] == "swarm.goal.wake":
            await self._scheduled_wake(job)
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
                await run_supervised_turn(
                    self.db,
                    turn,
                    {
                        **job,
                        "lease_owner": self.lease_owner,
                        "lease_epoch": self.leased_jobs[job["id"]],
                    },
                    self.run_turn,
                    completion=json.loads(job["payload_json"]).get("completion"),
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
