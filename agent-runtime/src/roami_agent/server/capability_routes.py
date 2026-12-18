"""Capability imports, markets, settings, and tool-directory endpoints."""

import json
from typing import Literal

from fastapi import Query, Request
from fastapi.responses import StreamingResponse

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.http import Owner
from roami_agent.server.market_preview_stream import preview_stream
from roami_agent.server.model_settings import ModelSettings
from roami_agent.server.skill_agent_installation import install_catalog_skill
from roami_agent.server.skill_package import MAX_PACKAGE_PAYLOAD_BYTES


async def _capability_payload(request: Request, maximum: int = 65536):
    body = bytearray()
    async for chunk in request.stream():
        body.extend(chunk)
        if len(body) > maximum:
            raise DomainError("CAPABILITY_IMPORT_TOO_LARGE", 413)
    try:
        return json.loads(body)
    except (ValueError, RecursionError):
        if len(body) > 65536:
            raise DomainError("CAPABILITY_IMPORT_TOO_LARGE", 413) from None
        raise DomainError("INVALID_CAPABILITY_IMPORT") from None


def mount_capability_routes(app, runtime):
    @app.get("/v1/capability-imports")
    async def capability_imports(owner: Owner):
        runtime.capability_settings.view(owner)
        return {"data": {"available": True, "maxBytes": 65536, "kinds": ["skills", "cli", "mcp"]}}

    @app.post("/v1/capability-imports/{kind}")
    async def import_capability(
        kind: Literal["skills", "cli", "mcp"], request: Request, owner: Owner
    ):
        ModelSettings.owner(owner)
        return {
            "data": await runtime.capability_imports.save(
                owner,
                kind,
                await _capability_payload(
                    request, MAX_PACKAGE_PAYLOAD_BYTES if kind == "skills" else 65536
                ),
            )
        }

    @app.put("/v1/capability-imports/{kind}/{name}")
    async def edit_capability(
        kind: Literal["skills", "cli", "mcp"], name: str, request: Request, owner: Owner
    ):
        ModelSettings.owner(owner)
        return {
            "data": await runtime.capability_imports.save(
                owner,
                kind,
                await _capability_payload(
                    request, MAX_PACKAGE_PAYLOAD_BYTES if kind == "skills" else 65536
                ),
                name,
            )
        }

    @app.delete("/v1/capability-imports/{kind}/{name}")
    async def remove_capability(kind: Literal["skills", "cli", "mcp"], name: str, owner: Owner):
        return {"data": await runtime.capability_imports.save(owner, kind, None, name, remove=True)}

    @app.post("/v1/capability-imports/mcp/{name}/connect")
    async def connect_capability(name: str, owner: Owner):
        return {"data": await runtime.capability_imports.connect_mcp(owner, name)}

    @app.get("/v1/tool-directory")
    async def tool_directory(
        owner: Owner,
        query: str = Query(default="", max_length=1000),
        kind: Literal["all", "mcp", "skill", "cli", "tool"] = "all",
        limit: int = Query(10, ge=1, le=20),
        offset: int = Query(0, ge=0),
    ):
        runtime.capability_settings.view(owner)
        return {"data": runtime.tools.directory.list(query, kind, limit, "worker", offset=offset)}

    @app.get("/v1/capability-markets")
    async def markets(owner: Owner):
        return {"data": runtime.capability_markets.view(owner)}

    @app.put("/v1/capability-markets")
    async def save_markets(owner: Owner, request: Request):
        ModelSettings.owner(owner)
        return {
            "data": await runtime.capability_markets.save(owner, await _capability_payload(request))
        }

    @app.get("/v1/capability-markets/{source}/search")
    async def search_market(
        source: str,
        owner: Owner,
        query: str = Query(default="", max_length=200),
        cursor: str = Query(default="", max_length=1000),
        view: Literal["all-time", "trending", "hot"] = "all-time",
    ):
        return {"data": await runtime.capability_markets.search(owner, source, query, cursor, view)}

    @app.post("/v1/capability-markets/preview")
    async def preview_market(owner: Owner, request: Request):
        ModelSettings.owner(owner)
        payload = await _capability_payload(request)
        if "application/x-ndjson" in request.headers.get("accept", ""):
            return StreamingResponse(
                preview_stream(runtime.capability_markets, owner, payload),
                media_type="application/x-ndjson",
                headers={"Cache-Control": "no-store", "X-Accel-Buffering": "no"},
            )
        return {
            "data": await runtime.capability_markets.installations.prepare(
                owner, payload, include_content=True
            )
        }

    @app.post("/v1/capability-markets/prepare")
    async def prepare_market_install(owner: Owner, request: Request):
        ModelSettings.owner(owner)
        return {
            "data": await runtime.capability_markets.installations.prepare(
                owner, await _capability_payload(request)
            )
        }

    @app.post("/v1/capability-markets/install")
    async def install_market_option(owner: Owner, request: Request):
        ModelSettings.owner(owner)
        return {
            "data": await runtime.capability_markets.installations.install(
                owner, await _capability_payload(request)
            )
        }

    @app.post("/v1/capability-skills/{name}/install")
    async def install_catalog_skill_to_agents(name: str, owner: Owner, request: Request):
        ModelSettings.owner(owner)
        payload = await _capability_payload(request)
        if not isinstance(payload, dict) or set(payload) - {"targets"}:
            raise DomainError("INVALID_SKILL_TARGET")
        result = await install_catalog_skill(runtime, owner, name, payload.get("targets"))
        return {"data": result, "catalog": runtime.capability_settings.view(owner)}

    @app.get("/v1/tool-directory/{name}")
    async def tool_operation(name: str, owner: Owner):
        runtime.capability_settings.view(owner)
        found = [
            item
            for item in runtime.tools.directory.list(name, "all", 20, "worker")["items"]
            if item["name"] == name
        ]
        if not found:
            raise DomainError("CAPABILITY_NOT_FOUND", 404)
        return {"data": found[0]}

    @app.post("/v1/tool-directory/{name}/call")
    async def call_operation(name: str, request: Request, owner: Owner):
        body = bytearray()
        async for chunk in request.stream():
            body.extend(chunk)
            if len(body) > 128000:
                raise DomainError("INVALID_TOOL_ARGUMENTS", 413)
        try:
            payload = json.loads(body)
        except ValueError:
            raise DomainError("INVALID_TOOL_ARGUMENTS") from None
        if isinstance(payload, dict) and "executionContext" in payload:
            context = payload["executionContext"]
            kind = context.get("kind") if isinstance(context, dict) else None
            capabilities = runtime.execution_capabilities.get(
                kind if isinstance(kind, str) else None, runtime.professional_capabilities
            )
            return {"data": await capabilities.call(name, payload, owner)}
        return {"data": await runtime.cli_commands.call(name, payload, owner)}

    @app.get("/v1/capability-settings")
    async def capabilities(owner: Owner):
        ModelSettings.owner(owner)
        await runtime.mcp.refresh()
        return {"data": runtime.capability_settings.view(owner)}

    @app.put("/v1/capability-settings")
    async def save_capabilities(request: Request, owner: Owner):
        body = bytearray()
        async for chunk in request.stream():
            body.extend(chunk)
            if len(body) > 4096:
                raise DomainError("INVALID_CAPABILITY_CONFIG", 413)
        try:
            patch = json.loads(body)
        except ValueError:
            raise DomainError("INVALID_CAPABILITY_CONFIG") from None
        return {"data": await runtime.capability_settings.save(owner, patch)}
