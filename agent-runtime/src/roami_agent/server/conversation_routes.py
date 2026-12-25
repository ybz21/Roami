"""Conversation CRUD, SSE event streaming, context compaction, and debug trace routes."""

import asyncio
import json
import os
from typing import Literal

from fastapi import Header, Query, Request
from fastapi.responses import StreamingResponse

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.http import (
    Compact,
    CreateConversation,
    Fork,
    InboundEvent,
    Owner,
    SendMessage,
)


def mount_conversation_routes(
    app, runtime, *, mount_conversation_intake=None, heartbeat_seconds=None
):
    get_heartbeat = heartbeat_seconds or (lambda: 10)

    @app.get("/v1/traces")
    async def execution_trace(
        owner: Owner,
        turn_id: str | None = Query(default=None, alias="turnId", max_length=200),
        task_id: str | None = Query(default=None, alias="taskId", max_length=200),
        format: Literal["json", "chrome"] = "json",
    ):
        return {
            "data": await runtime.traces.get(
                owner, turn_id=turn_id, task_id=task_id, chrome=format == "chrome"
            )
        }

    @app.get("/v1/conversations/{cid}/debug")
    async def execution_debug(
        cid: str,
        owner: Owner,
        branch: str | None = Query(default=None, max_length=200),
        minutes: Literal["15", "60", "1440"] = "60",
        offset: int = Query(0, ge=0),
        queue_offset: int = Query(0, alias="queueOffset", ge=0),
        task_offset: int = Query(0, alias="taskOffset", ge=0),
        limit: int = Query(50, ge=1, le=200),
        include_context: bool = Query(False, alias="includeContext"),
    ):
        return {
            "data": await runtime.debug.snapshot(
                owner,
                cid,
                branch_id=branch,
                minutes=int(minutes),
                offset=offset,
                queue_offset=queue_offset,
                task_offset=task_offset,
                limit=limit,
                include_context=include_context,
            )
        }

    @app.get("/v1/conversations/{cid}/debug/trace")
    async def scoped_execution_trace(
        cid: str,
        owner: Owner,
        branch: str | None = Query(default=None, max_length=200),
        turn_id: str | None = Query(default=None, alias="turnId", max_length=200),
        task_id: str | None = Query(default=None, alias="taskId", max_length=200),
        format: Literal["json", "chrome"] = "json",
    ):
        return {
            "data": await runtime.debug.trace(
                owner,
                cid,
                branch_id=branch,
                turn_id=turn_id,
                task_id=task_id,
                chrome=format == "chrome",
            )
        }

    @app.get("/v1/conversations")
    async def list_conversations(owner: Owner):
        return {"data": await runtime.conversations.list(owner)}

    @app.post("/v1/main-conversation")
    async def main_conversation(owner: Owner):
        return {"data": await runtime.conversations.main(owner)}

    @app.post("/v1/main-conversation/inbound-events", status_code=202)
    async def main_conversation_inbound_event(body: InboundEvent, owner: Owner):
        main = await runtime.conversations.main(owner)
        lines = [
            f"[IM 入站触发 · {body.sourcePlugin} · 规则 {body.ruleId}({body.ruleVersion})]",
            f"触发方式: {body.triggerMode} | 宿主授权动作上限: {body.effectiveAction}",
        ]
        if body.hint:
            lines.append(f"处理提示: {body.hint}")
        for msg in body.messages:
            sender = msg.sender_name or msg.sender_id or "对方"
            target = msg.chat_name or msg.chat_id
            lines.append(f"- [{msg.platform}/{target}] {sender}: {msg.text}")
        submitted = await runtime.chat.submit(
            owner, main["id"], body.eventUid, "\n".join(lines), []
        )
        return {
            "data": {
                "conversationId": main["id"],
                "eventUid": body.eventUid,
                "effectiveAction": body.effectiveAction,
                "submission": submitted,
            }
        }

    if mount_conversation_intake is not None:
        mount_conversation_intake(app, runtime)
    else:

        @app.post("/v1/conversations", status_code=201)
        async def create_conversation(body: CreateConversation, owner: Owner):
            return {
                "data": await runtime.conversations.create(
                    owner, body.title, request_key=body.requestKey
                )
            }

        @app.post("/v1/conversations/{cid}/messages", status_code=202)
        async def send(cid: str, body: SendMessage, owner: Owner):
            return {
                "data": await runtime.chat.submit(
                    owner, cid, body.requestKey, body.text, body.attachmentIds
                )
            }

    @app.get("/v1/conversations/{cid}/activities/{aid}")
    async def activity_detail(cid: str, aid: str, owner: Owner, branchId: str | None = None):
        return {"data": await runtime.conversations.activity_detail(owner, cid, aid, branchId)}

    @app.get("/v1/conversations/{cid}/identity")
    async def conversation_identity(cid: str, owner: Owner):
        return {"data": await runtime.conversations.identity(owner, cid)}

    @app.get("/v1/conversations/{cid}/messages")
    async def messages(
        cid: str,
        owner: Owner,
        branch: str | None = None,
        limit: int | None = Query(None, ge=1, le=100),
        before: str | None = Query(None, max_length=200),
        anchor: str | None = Query(None, max_length=200),
    ):
        if limit is not None:
            return {
                "data": await runtime.conversations.page(
                    owner, cid, branch, before=before, anchor=anchor, limit=limit
                )
            }
        return {"data": await runtime.conversations.messages(owner, cid, branch)}

    @app.get("/v1/conversations/{cid}/messages/{mid}")
    async def full_message(cid: str, mid: str, owner: Owner, branch: str | None = None):
        return {"data": await runtime.conversations.message_detail(owner, cid, mid, branch)}

    @app.delete("/v1/conversations/{cid}/messages/{mid}")
    async def delete_message(cid: str, mid: str, owner: Owner):
        return {"data": await runtime.conversations.delete_message(owner, cid, mid)}

    @app.post("/v1/conversations/{cid}/fork")
    async def fork(cid: str, body: Fork, owner: Owner):
        return {"data": await runtime.conversations.fork(owner, cid, body.messageId)}

    @app.get("/v1/conversations/{cid}/events")
    async def events(
        cid: str,
        request: Request,
        owner: Owner,
        after: int = Query(0, ge=0),
        summaries: bool = False,
        last_event_id: str | None = Header(default=None, alias="Last-Event-ID"),
    ):
        await runtime.conversations.get(owner, cid)
        try:
            cursor = max(after, int(last_event_id or 0))
        except ValueError as exc:
            raise DomainError("INVALID_EVENT_CURSOR") from exc
        if cursor < 0:
            raise DomainError("INVALID_EVENT_CURSOR")

        async def stream():
            nonlocal cursor
            with runtime.db.conversation_events.subscribe(cid) as changed:
                yield ": connected\n\n"
                while not await request.is_disconnected():
                    # Clear before reading so a commit during replay cannot lose its wakeup.
                    changed.clear()
                    batch = (
                        await runtime.conversations.events(owner, cid, cursor, summaries=True)
                        if summaries
                        else await runtime.conversations.events(owner, cid, cursor)
                    )
                    for item in batch:
                        cursor = item["id"]
                        yield f"id: {cursor}\nevent: {item['kind']}\ndata: {json.dumps(item, ensure_ascii=False)}\n\n"
                    if batch:
                        continue
                    while not changed.is_set():
                        try:
                            await asyncio.wait_for(changed.wait(), timeout=get_heartbeat())
                        except TimeoutError:
                            yield ": ping\n\n"

        return StreamingResponse(
            stream(),
            media_type="text/event-stream",
            headers={"Cache-Control": "no-cache, no-transform", "X-Accel-Buffering": "no"},
        )

    @app.get("/v1/conversations/{cid}/context")
    async def context(
        cid: str, owner: Owner, branch: str | None = Query(default=None, max_length=200)
    ):
        result = await runtime.context.project(owner, cid, branch_id=branch)
        return {
            "data": {
                "managed": getattr(runtime, "managed_parent", False),
                "pid": os.getpid(),
                "version": os.environ.get("ROAMI_AGENT_VERSION", ""),
                "model": runtime.model.model,
                **{k: v for k, v in result.items() if k != "messages"},
            }
        }

    @app.get("/v1/conversations/{cid}/context/snapshots/{snapshot_id}")
    async def snapshot(cid: str, snapshot_id: str, owner: Owner):
        return {"data": await runtime.context.snapshot(owner, cid, snapshot_id)}

    @app.post("/v1/conversations/{cid}/compact", status_code=202)
    async def compact(cid: str, body: Compact, owner: Owner):
        job = await runtime.context.request(owner, cid, body.requestKey, body.focus)
        runtime.wakeup.set()
        return {"data": {"operationId": job["id"], "state": job["state"]}}

    @app.get("/v1/conversations/{cid}/compactions/{job_id}")
    async def compaction(cid: str, job_id: str, owner: Owner):
        return {"data": await runtime.context.compaction(owner, cid, job_id)}

    @app.post("/v1/conversations/{cid}/compactions/{job_id}/cancel")
    async def cancel_compaction(cid: str, job_id: str, owner: Owner):
        return {"data": await runtime.context.cancel(owner, cid, job_id)}
