"""Private ASGI transport. The public Go gateway is the only login/auth boundary."""

import os
from contextlib import asynccontextmanager

from fastapi import FastAPI, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse

from roami_agent.protocol.commands import COMMANDS
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.http import Owner
from roami_agent.server.artifact_routes import mount_artifact_routes
from roami_agent.server.capability_routes import mount_capability_routes
from roami_agent.server.conversation_routes import mount_conversation_routes
from roami_agent.server.execution_routes import mount_main_execution_routes
from roami_agent.server.installation import Installation
from roami_agent.server.memory_routes import mount_memory_routes
from roami_agent.server.model_routes import mount_model_routes
from roami_agent.server.notification_routes import mount_notification_routes
from roami_agent.server.swarm_routes import mount_swarm_routes
from roami_agent.server.task_routes import mount_task_routes

EVENT_HEARTBEAT_SECONDS = 10

__all__ = ["EVENT_HEARTBEAT_SECONDS", "Owner", "create_app"]


def create_app(
    runtime,
    *,
    manage_lifecycle=True,
    mount_conversation_intake=None,
    status_capabilities=None,
    socket_auth=None,
):
    extension_capabilities = dict(status_capabilities or {})

    @asynccontextmanager
    async def lifespan(app):
        if manage_lifecycle:
            await runtime.start()
        yield
        if manage_lifecycle:
            await runtime.close()

    app = FastAPI(
        title="Roami Agent", lifespan=lifespan, docs_url=None, redoc_url=None, openapi_url=None
    )

    mount_swarm_routes(app, runtime, socket_auth=socket_auth)
    installation = Installation(runtime)

    @app.middleware("http")
    async def installation_fence(request, call_next):
        if (
            installation.active
            and request.method not in {"GET", "HEAD"}
            and request.url.path != "/internal/installation/quiesce"
        ):
            return JSONResponse({"error": {"code": "AGENT_UPGRADE_IN_PROGRESS"}}, status_code=503)
        if socket_auth is not None:
            try:
                await socket_auth.protect_team_resource(request, runtime.db)
            except DomainError as exc:
                return JSONResponse({"error": {"code": exc.code}}, status_code=exc.status)
        return await call_next(request)

    @app.post("/internal/installation/quiesce")
    async def quiesce(request: Request, owner: Owner):
        try:
            body = await request.json()
        except ValueError:
            raise DomainError("INVALID_REQUEST") from None
        return {"data": await installation.quiesce(owner, body)}

    @app.exception_handler(DomainError)
    async def domain_error(request, exc):
        return JSONResponse({"error": {"code": exc.code}}, status_code=exc.status)

    @app.exception_handler(RequestValidationError)
    async def invalid_payload(request, exc):
        parts = []
        for item in exc.errors()[:5]:
            loc = ".".join(str(p) for p in item.get("loc", ()))
            msg = str(item.get("msg", "")).strip()
            parts.append(f"{loc}: {msg}" if loc and msg else (loc or msg))
        detail = "; ".join(p for p in parts if p)[:500]
        error = {"code": "INVALID_REQUEST"}
        if detail:
            error["message"] = detail
        return JSONResponse({"error": error}, status_code=422)

    @app.get("/v1/status")
    async def status(owner: Owner):
        return {
            "data": {
                **extension_capabilities,
                "managed": getattr(runtime, "managed_parent", False),
                "pid": os.getpid(),
                "version": os.environ.get("ROAMI_AGENT_VERSION", ""),
                "model": runtime.model.model,
                "configured": bool(runtime.model.model),
                "conversationIdentity": True,
                "memoryTimezone": runtime.memory.daily.timezone,
                "commands": COMMANDS,
                "images": runtime.settings.route("main").capabilities.get("images") is True,
                "writerBacklog": runtime.db.pending,
            }
        }

    mount_capability_routes(app, runtime)
    mount_model_routes(app, runtime)
    mount_notification_routes(app, runtime)
    mount_artifact_routes(app, runtime)
    mount_main_execution_routes(app, runtime)
    mount_conversation_routes(
        app,
        runtime,
        mount_conversation_intake=mount_conversation_intake,
        heartbeat_seconds=lambda: EVENT_HEARTBEAT_SECONDS,
    )
    mount_task_routes(app, runtime, socket_auth=socket_auth)
    mount_memory_routes(app, runtime)

    return app
