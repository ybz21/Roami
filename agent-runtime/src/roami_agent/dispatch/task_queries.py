"""Task read views, conversations, activity feeds, and listing projections."""

import json

from roami_agent.conversation.activity import conversation_activity
from roami_agent.conversation.activity_payloads import activity_payload
from roami_agent.dispatch.navigation_recovery import stopped_navigation
from roami_agent.dispatch.task_sessions import session_closure
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row, rows
from roami_agent.storage.native_interaction import native_interaction_code
from roami_agent.storage.native_tool_observations import tool_diagnostic
from roami_agent.storage.swarm_state_machine import receipt_for_run
from roami_agent.storage.task_context import model_task_projection
from roami_agent.storage.task_reports import reported_progress
from roami_agent.storage.transcript_repository import history, owned


class TaskQueryMixin:
    @staticmethod
    def _view(db, task):
        native = row(
            db, "SELECT id,conversation_id FROM native_sessions WHERE task_id=?", (task["id"],)
        )
        task["nativeSession"] = (
            {"id": native["id"], "conversationId": native["conversation_id"]} if native else None
        )
        task["sessionClosure"] = session_closure(db, task["id"])
        target = json.loads(task.get("target_json") or "null") or json.loads(
            task["intent_json"]
        ).get("target", {})
        task["projectId"] = target.get("projectId")
        task["latestAttempt"] = row(
            db,
            "SELECT id AS runId,state,session_id AS sessionId,agent_conversation_id AS agentConversationId,executor_kind AS executorKind,result_json AS inspectionResultJson,"
            "CASE WHEN task_revision=? AND json_valid(result_json) THEN CASE "
            "WHEN json_type(result_json,'$.summary')='text' THEN substr(json_extract(result_json,'$.summary'),1,240) END END AS summary "
            "FROM task_attempts WHERE task_id=? ORDER BY attempt_no DESC LIMIT 1",
            (task["revision"], task["id"]),
        )
        if task["latestAttempt"]:
            result_json = task["latestAttempt"].pop("inspectionResultJson")
            result = json.loads(result_json) if result_json else {}
            if result_json:
                receipt = receipt_for_run(db, task["id"], task["latestAttempt"]["runId"])
                if receipt:
                    task["latestAttempt"]["executionReceipt"] = receipt
            task["latestAttempt"]["outcomeKnown"] = result.get(
                "outcomeKnown", False if task["latestAttempt"]["state"] == "unknown" else None
            )
            task["latestAttempt"]["stopConfirmed"] = result.get("inputStopped") is True or (
                task["latestAttempt"]["state"] in {"succeeded", "failed", "cancelled"}
                and bool(result)
                and result.get("outcomeKnown") is not False
                and result.get("inputStopped") is not False
            )
            if task["state"] == "running" and task["latestAttempt"]["state"] == "running":
                code = native_interaction_code(
                    db, task["id"], task["latestAttempt"]["runId"], task["revision"]
                )
                if code:
                    task["latestAttempt"]["interactionCode"] = code
            if task["latestAttempt"]["state"] == "unknown":
                observation = row(
                    db,
                    "SELECT payload_json FROM events WHERE task_id=? "
                    "AND kind='task.observation_unknown' AND json_extract(payload_json,'$.runId')=? "
                    "ORDER BY id DESC LIMIT 1",
                    (task["id"], task["latestAttempt"]["runId"]),
                )
                if observation:
                    task["latestAttempt"]["observationErrorCode"] = json.loads(
                        observation["payload_json"]
                    ).get("errorCode")
                run = row(
                    db,
                    "SELECT * FROM task_attempts WHERE id=?",
                    (task["latestAttempt"]["runId"],),
                )
                task["latestAttempt"]["navigationRecoveryAvailable"] = bool(
                    stopped_navigation(db, task, run)
                )
                if task["latestAttempt"]["navigationRecoveryAvailable"]:
                    task["latestAttempt"]["recovery"] = (
                        "This outcome is unknown; previous assistant success claims are not verification. "
                        "For a new user lookup request, continue this original task with task_steer "
                        "at its current revision and retrieve sources again. Status, old reports and "
                        "remembered quotas are not fresh lookup evidence."
                    )
            preparation = row(
                db,
                "SELECT payload_json FROM events WHERE event_key=?",
                ("workspace:" + task["latestAttempt"]["runId"],),
            )
            if preparation:
                task["latestAttempt"]["workspace"] = json.loads(preparation["payload_json"])[
                    "workspace"
                ]
        return task

    async def conversation(self, owner, task_id, run_id=None):
        def read(db):
            task = row(db, "SELECT * FROM tasks WHERE id=? AND owner_id=?", (task_id, owner))
            if not task:
                raise DomainError("TASK_NOT_FOUND", 404)
            owned(db, owner, task["origin_conversation_id"])
            if task["origin_message_id"] not in {
                m["id"] for m in history(db, task["origin_branch_id"])
            }:
                raise DomainError("TASK_SOURCE_FORGOTTEN", 404)
            run = row(
                db,
                "SELECT a.*,b.conversation_id FROM task_attempts a "
                "JOIN branches b ON b.id=a.native_branch_id WHERE a.task_id=? "
                + ("AND a.id=? " if run_id else "")
                + "ORDER BY a.attempt_no DESC LIMIT 1",
                (task_id, run_id) if run_id else (task_id,),
            )
            if not run:
                raise DomainError("TASK_CONVERSATION_NOT_FOUND", 404)
            conversation = owned(db, owner, run["conversation_id"])
            started = row(
                db,
                "SELECT turn_id FROM events WHERE task_id=? AND kind IN ('task.started','task.preparing') "
                "AND json_extract(payload_json,'$.runId')=? ORDER BY id LIMIT 1",
                (task_id, run["id"]),
            )
            turn_id = started["turn_id"] if started else None
            return {
                "conversation": conversation,
                "branchId": run["native_branch_id"],
                "messages": [
                    dict(m, content=json.loads(m["content_json"]))
                    for m in history(db, run["native_branch_id"])
                    if m["role"] in {"user", "assistant"} and turn_id and m["turn_id"] == turn_id
                ],
                "turns": [],
                "activities": [],
                "snapshotCursor": 0,
            }

        return await self.db.call(read)

    async def activities(self, owner, task_id, activity_id=None):
        def read(db):
            task = row(db, "SELECT * FROM tasks WHERE id=? AND owner_id=?", (task_id, owner))
            if not task:
                raise DomainError("TASK_NOT_FOUND", 404)
            cid, branch = task["origin_conversation_id"], task["origin_branch_id"]
            owned(db, owner, cid)
            if activity_id:
                return activity_payload(db, owner, cid, activity_id, branch, task_id=task_id)
            return conversation_activity(db, cid, history(db, branch), task_id=task_id)

        return await self.db.call(read)

    async def get(self, owner, task_id):
        def read(db):
            task = row(db, "SELECT * FROM tasks WHERE id=? AND owner_id=?", (task_id, owner))
            if not task:
                raise DomainError("TASK_NOT_FOUND", 404)
            attempts = rows(
                db,
                "SELECT id,attempt_no AS attemptNo,task_revision AS revision,state,session_id AS sessionId,agent_conversation_id AS agentConversationId,started_ms AS startedMs,finished_ms AS finishedMs,native_branch_id,result_json FROM task_attempts WHERE task_id=? ORDER BY attempt_no DESC LIMIT 21",
                (task_id,),
            )
            for attempt in attempts:
                attempt["hasConversation"] = bool(attempt.pop("native_branch_id"))
                result_json = attempt.pop("result_json")
                attempt["result"] = json.loads(result_json) if result_json else None
                attempt["progress"] = reported_progress(db, task_id, attempt["id"])
                if diagnostic := tool_diagnostic(db, task_id, attempt["id"], attempt["revision"]):
                    attempt["toolDiagnostic"] = diagnostic
            children = rows(
                db,
                "SELECT * FROM tasks WHERE parent_task_id=? AND owner_id=? ORDER BY created_ms DESC LIMIT 101",
                (task_id, owner),
            )
            verdict = row(
                db,
                "SELECT payload_json FROM events WHERE task_id=? "
                "AND kind IN ('task.succeeded','task.failed','task.waiting_user','task.cancelled','task.interrupted') "
                "ORDER BY id DESC LIMIT 1",
                (task_id,),
            )
            payload = json.loads(verdict["payload_json"]) if verdict else {}
            outcome = None
            if (
                payload.get("taskRevision") == task["revision"]
                and attempts
                and payload.get("runId") == attempts[0]["id"]
            ):
                result = payload.get("result", {})
                outcome = {"state": task["state"], "errorCode": result.get("errorCode")}
            return {
                "outcome": outcome,
                "task": self._view(db, task),
                "steering": self.revisions._receipt(steering)
                if (
                    steering := row(
                        db,
                        "SELECT * FROM jobs WHERE aggregate_id=? AND kind='task.steer' ORDER BY rowid DESC LIMIT 1",
                        (task_id,),
                    )
                )
                else None,
                "sessionClosure": session_closure(db, task_id),
                "attempts": attempts[:20],
                "attemptsTruncated": len(attempts) > 20,
                "children": [self._view(db, child) for child in children[:100]],
                "childrenTruncated": len(children) > 100,
            }

        detail = await self.db.call(read)
        if self.deliverables:
            detail["delivery"] = await self.deliverables.collect(owner, detail)
        return detail

    async def page(self, owner, cid=None, *, before=None, limit=20, state_filter="all"):
        from roami_agent.dispatch.task_list import task_page

        return await self.db.call(
            lambda db: task_page(
                db, owner, cid, before=before, limit=limit, state_filter=state_filter
            )
        )

    async def list(self, owner, cid=None, *, for_model=False, task_id=None, exclude_task_ids=()):
        def read(db):
            if cid:
                owned(db, owner, cid)
            tasks = rows(
                db,
                "SELECT * FROM tasks WHERE owner_id=?"
                + (" AND origin_conversation_id=?" if cid else "")
                + (" AND id=?" if task_id else "")
                + (" AND id NOT IN (SELECT value FROM json_each(?))" if exclude_task_ids else "")
                + " ORDER BY created_ms DESC LIMIT 200",
                (
                    owner,
                    *((cid,) if cid else ()),
                    *((task_id,) if task_id else ()),
                    *((encoded(list(exclude_task_ids)),) if exclude_task_ids else ()),
                ),
            )
            tasks = [self._view(db, task) for task in tasks]
            return model_task_projection(db, owner, tasks) if for_model else tasks

        return await self.db.call(read)
