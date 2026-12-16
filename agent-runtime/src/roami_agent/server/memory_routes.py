"""Memory search, catalog browsing, history, and confirmation endpoints."""

from typing import Literal

from fastapi import Query

from roami_agent.protocol.http import ConfirmMemory, Owner, SaveMemory


def mount_memory_routes(app, runtime):
    @app.get("/v1/memories")
    async def memories(
        owner: Owner,
        query: str = Query("", max_length=1000),
        conversationId: str | None = None,
        projectId: str | None = None,
        taskId: str | None = None,
        dayKey: str | None = None,
        timezone: str | None = None,
        state: Literal["active", "candidate", "conflict"] = "active",
        kind: Literal["fact", "decision", "preference", "summary"] | None = None,
    ):
        if state != "active":
            return {
                "data": await runtime.memory.candidates(
                    owner,
                    conversation_id=conversationId,
                    project_id=projectId,
                    task_id=taskId,
                    day_key=dayKey,
                    timezone=timezone,
                    kind=kind,
                    query=query,
                    state=state,
                )
            }
        if dayKey:
            timezone = timezone or runtime.memory.daily.timezone
            await runtime.memory.daily.refresh(owner, dayKey, timezone)
        return {
            "data": await runtime.memory.search(
                owner,
                query,
                conversation_id=conversationId,
                project_id=projectId,
                task_id=taskId,
                day_key=dayKey,
                timezone=timezone,
                kind=kind,
            )
        }

    @app.get("/v1/memories/catalog")
    async def memory_catalog(
        owner: Owner,
        query: str = Query("", max_length=1000),
        state: Literal["active", "candidate", "conflict", "review"] = "active",
        conversationId: str | None = None,
        projectId: str | None = None,
        taskId: str | None = None,
        dayKey: str | None = None,
        timezone: str | None = None,
        kind: Literal["fact", "decision", "preference", "summary"] | None = None,
        personalOnly: bool = False,
        scope: Literal["all", "personal", "project", "conversation", "task"] = "all",
        category: Literal["all", "knowledge", "activity"] = "all",
        limit: int = Query(20, ge=1, le=100),
        offset: int = Query(0, ge=0),
        before: int | None = Query(None, ge=0),
        compact: bool = False,
    ):
        if dayKey:
            timezone = timezone or runtime.memory.daily.timezone
            await runtime.memory.daily.refresh(owner, dayKey, timezone)
        return {
            "data": await runtime.memory.catalog.list(
                owner,
                query=query,
                state=state,
                conversation_id=conversationId,
                project_id=projectId,
                task_id=taskId,
                day_key=dayKey,
                timezone=timezone,
                kind=kind,
                personal_only=personalOnly,
                scope=scope,
                category=category,
                limit=limit,
                offset=offset if before is None else before,
                compact=compact,
            )
        }

    @app.get("/v1/memories/facets")
    async def memory_facets(
        owner: Owner,
        state: Literal["active", "review"] = "active",
        category: Literal["knowledge", "activity"] = "knowledge",
    ):
        return {"data": await runtime.memory.catalog.facets(owner, state=state, category=category)}

    @app.get("/v1/memories/{memory_id}/detail")
    async def memory_detail(memory_id: str, owner: Owner):
        return {"data": await runtime.memory.details.get(owner, memory_id)}

    @app.get("/v1/memories/{memory_id}/history")
    async def memory_history(memory_id: str, owner: Owner):
        return {"data": await runtime.memory.details.history(owner, memory_id)}

    @app.get("/v1/memories/{memory_id}")
    async def get_memory(memory_id: str, owner: Owner):
        return {"data": await runtime.memory.get(owner, memory_id)}

    @app.post("/v1/memories", status_code=201)
    async def save_memory(body: SaveMemory, owner: Owner):
        return {
            "data": await runtime.memory.save(
                owner,
                body.title,
                body.body,
                body.sourceMessageId,
                kind=body.kind,
                project_id=body.projectId,
                conversation_id=body.conversationId,
                task_id=body.taskId,
                day_key=body.dayKey,
            )
        }

    @app.delete("/v1/memories/{memory_id}")
    async def forget(memory_id: str, owner: Owner, forgetSources: bool = True):
        return {"data": await runtime.memory.forget(owner, memory_id, forget_sources=forgetSources)}

    @app.post("/v1/memories/{memory_id}/confirm")
    async def confirm_memory(memory_id: str, body: ConfirmMemory, owner: Owner):
        return {
            "data": await runtime.memory.confirm(
                owner, memory_id, body.accepted, expected_current_id=body.expectedCurrentId
            )
        }

    @app.get("/v1/memories/{memory_id}/sources")
    async def memory_sources(memory_id: str, owner: Owner):
        return {"data": await runtime.memory.evidence(owner, memory_id)}
