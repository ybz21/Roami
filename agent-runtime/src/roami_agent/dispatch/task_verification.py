"""Task verification, native read-only checks, and acceptance confirmation."""

import asyncio
import json
import logging

from roami_agent.dispatch.web_evidence import retrieved_sources
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import now_ms
from roami_agent.storage.database import row, rows

log = logging.getLogger(__name__)


class TaskVerificationMixin:
    async def verify(self, job):
        task = await self.db.call(
            lambda db: row(db, "SELECT * FROM tasks WHERE id=?", (job["aggregate_id"],))
        )
        run = await self.db.call(
            lambda db: row(
                db,
                "SELECT * FROM task_attempts WHERE id=?",
                (json.loads(job["payload_json"])["runId"],),
            )
        )
        if (
            not task
            or not run
            or task["revision"] != run["task_revision"]
            or task["state"] not in {"verifying", "cancelling"}
        ):
            await self.db.call(
                lambda db: db.execute("UPDATE jobs SET state='done' WHERE id=?", (job["id"],)),
                write=True,
            )
            return
        children = await self.db.call(
            lambda db: rows(
                db,
                "SELECT * FROM tasks WHERE parent_task_id=? AND COALESCE(json_extract(intent_json,'$.parentTaskRevision'),1)=?",
                (task["id"], task["revision"]),
            )
        )
        if any(
            c["state"] not in {"succeeded", "failed", "cancelled", "interrupted"} for c in children
        ):
            await self.db.call(
                lambda db: db.execute(
                    "UPDATE jobs SET available_ms=? WHERE id=?", (now_ms() + 100, job["id"])
                ),
                write=True,
            )
            return
        result = json.loads(run["result_json"])
        if children:
            result["children"] = [
                {
                    "taskId": c["id"],
                    "state": c["state"],
                    "goal": json.loads(c["intent_json"])["goal"],
                    "result": await self.db.call(
                        lambda db, c=c: row(
                            db,
                            "SELECT result_json FROM task_attempts WHERE task_id=? ORDER BY attempt_no DESC LIMIT 1",
                            (c["id"],),
                        )
                    ),
                }
                for c in children
            ]
            if (
                task["state"] != "cancelling"
                and result["state"] != "cancelled"
                and any(c["state"] != "succeeded" for c in children)
            ):
                result["state"] = "failed"
        verified = False
        uncertain_result = (
            result.get("outcomeKnown") is False or result.get("inputStopped") is False
        )
        if (
            result["state"] == "succeeded"
            and task["state"] != "cancelling"
            and not uncertain_result
        ):
            if self.verifier:
                self.verifying.add(task["id"])
                try:
                    verified = await asyncio.wait_for(
                        self.verifier(task, result), self.verification_timeout
                    )
                except asyncio.CancelledError:
                    if self.stopping:
                        raise
                    current = await self.db.call(
                        lambda db: row(db, "SELECT state FROM tasks WHERE id=?", (task["id"],))
                    )
                    if current["state"] != "cancelling":
                        raise
                    await self.complete(task, run, result, "cancelled", job_id=job["id"])
                    return
                except Exception as exc:  # noqa: BLE001 — injected verifier boundary
                    # Verifier diagnostics may contain provider credentials or private evidence.
                    log.warning("Task verifier unavailable: %s", type(exc).__name__)
                    result = {
                        **result,
                        "verification": {
                            "state": "unavailable",
                            "errorCode": "VERIFICATION_TIMEOUT"
                            if isinstance(exc, TimeoutError)
                            else "VERIFICATION_FAILED",
                        },
                    }
                finally:
                    self.verifying.discard(task["id"])
            elif (
                run["executor_kind"] == "native"
                and json.loads(task["intent_json"])["target"].get("resourceOnly") is True
            ):
                sources = await self.db.call(
                    lambda db: retrieved_sources(db, task, run, result.get("summary", ""))
                )
                verified = bool(sources) and await self.native_result_verified(task, run, result)
                result["verification"] = {
                    "kind": "browser_retrieval",
                    "state": "retrieved" if sources else "missing",
                    "sources": sources,
                }
                if not sources:
                    result = {
                        **result,
                        "state": "failed",
                        "errorCode": "WEB_RETRIEVAL_EVIDENCE_MISSING",
                    }
            else:
                verified = await self.native_result_verified(task, run, result)
        from roami_agent.storage.swarm_evidence import validate_evidence

        declared = await validate_evidence(self.db, task, run)
        if declared and result["state"] == "succeeded":
            result["verification"] = declared
            verified = False
        state = (
            "interrupted"
            if uncertain_result
            else result["state"]
            if result["state"] != "succeeded"
            else "succeeded"
            if verified
            else "waiting_user"
        )
        await self.complete(task, run, result, state, job_id=job["id"])

    async def native_result_verified(self, task, run, result):
        # Native read-only answers can finish; writes require explicit acceptance.
        continuation = json.loads(task["intent_json"]).get("continuation", {})
        verified_through = continuation.get("verifiedThroughRevision", 0)
        retrieval = json.loads(task["intent_json"]).get("target", {}).get("resourceOnly") is True

        def written(db):
            return row(
                db,
                "SELECT x.id FROM tool_calls x JOIN turns t ON t.id=x.turn_id "
                "WHERE t.branch_id=? AND x.effect='write' AND x.tool_name!='delegate' "
                "AND (?=0 OR (x.tool_name!='browser_open' AND (x.tool_name!='browser_act' "
                "OR COALESCE(json_extract(x.arguments_json,'$.kind'),'')!='goto'))) "
                "AND (?=0 OR EXISTS(SELECT 1 FROM events e JOIN task_attempts a "
                "ON a.id=json_extract(e.payload_json,'$.runId') "
                "WHERE e.turn_id=x.turn_id AND e.kind IN ('task.started','task.preparing') "
                "AND a.task_id=? AND a.task_revision>?)) LIMIT 1",
                (
                    run["native_branch_id"],
                    retrieval,
                    verified_through,
                    task["id"],
                    verified_through,
                ),
            )

        writes = await self.db.call(written)
        return (
            run["executor_kind"] == "native"
            and not continuation.get("requiresAcceptance", False)
            and not writes
            and bool(result.get("summary", "").strip())
        )

    async def confirm(
        self,
        owner,
        task_id,
        accepted,
        *,
        revision=None,
        run_id=None,
        evidence=None,
        prepare_confirmation=None,
    ):
        task = await self.db.call(
            lambda db: row(db, "SELECT * FROM tasks WHERE id=? AND owner_id=?", (task_id, owner))
        )
        if not task:
            raise DomainError("TASK_NOT_FOUND", 404)
        if revision is not None and task["revision"] != revision:
            raise DomainError("TASK_REVISION_CHANGED", 409)
        run = await self.db.call(
            lambda db: row(
                db,
                "SELECT * FROM task_attempts WHERE task_id=? AND task_revision=? ORDER BY attempt_no DESC LIMIT 1",
                (task_id, task["revision"]),
            )
        )
        if run_id is not None and (not run or run["id"] != run_id):
            raise DomainError("TASK_RESULT_SUPERSEDED", 409)
        if (
            accepted
            and task["state"] in {"preparing", "running"}
            and run
            and run["state"] == "unknown"
            and run["executor_kind"] == "cli"
            and revision is not None
            and run_id is not None
            and getattr(self.executor, "can_reconcile", False)
        ):
            from roami_agent.dispatch.task_confirmation import reconcile_confirmation

            await reconcile_confirmation(self, owner, task, run)
            settled = await self.db.call(
                lambda db: row(
                    db,
                    "SELECT t.state FROM tasks t JOIN task_attempts a ON a.task_id=t.id "
                    "WHERE t.id=? AND t.revision=? AND a.id=? AND a.attempt_no="
                    "(SELECT MAX(attempt_no) FROM task_attempts WHERE task_id=t.id)",
                    (task_id, revision, run_id),
                )
            )
            if settled and settled["state"] == "succeeded":
                return {"taskId": task_id, "state": "succeeded"}
            return await self.confirm(
                owner, task_id, accepted, revision=revision, run_id=run_id, evidence=evidence
            )
        if task["state"] != "waiting_user":
            raise DomainError("TASK_NOT_WAITING_VERIFICATION", 409)
        result = json.loads(run["result_json"])
        if accepted:
            from roami_agent.storage.swarm_evidence import validate_evidence

            declared = await validate_evidence(self.db, task, run, acceptance=evidence)
            if declared:
                if declared["missing"] or declared["externalAction"] == "unconfirmed":
                    raise DomainError("SWARM_DELIVERABLE_EVIDENCE_REQUIRED", 409)
                result["verification"] = {**declared, "state": "accepted", "actor": owner}
        await self.complete(
            task,
            run,
            result,
            "succeeded" if accepted else "failed",
            confirmation=True,
            prepare_confirmation=prepare_confirmation,
        )
        self.wakeup.set()
        return {"taskId": task_id, "state": "succeeded" if accepted else "failed"}
