"""Model configuration, verification, probing, and archived usage routes."""

import json
from typing import Literal

from fastapi import Query, Request

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.http import Owner
from roami_agent.server.model_settings import ModelSettings


async def _read_model_patch(request: Request):
    body = bytearray()
    async for chunk in request.stream():
        body.extend(chunk)
        if len(body) > 32_000:
            raise DomainError("INVALID_MODEL_CONFIG", 413)
    try:
        return json.loads(body)
    except ValueError:
        raise DomainError("INVALID_MODEL_CONFIG") from None


def mount_model_routes(app, runtime):
    @app.get("/v1/model-settings")
    async def model_settings(owner: Owner):
        return {"data": runtime.model_settings.view(owner)}

    @app.post("/v1/model-settings/verify")
    async def verify_model_settings(owner: Owner):
        from roami_agent.server.model_verification import verify_models

        return {"data": await verify_models(runtime.model_settings, owner)}

    @app.get("/v1/model-usage")
    async def model_usage(
        owner: Owner,
        days: int = Query(default=7, ge=0, le=90),
        day: str | None = Query(default=None, max_length=10),
    ):
        ModelSettings.owner(owner)
        from roami_agent.providers.model_billing import ModelBilling

        history = ModelBilling(runtime.db, lambda: None, lambda: runtime.settings.memory_timezone)
        return {
            "data": {
                **await history.view(days=days, day=day),
                "archived": True,
                "gatewayManaged": True,
            }
        }

    @app.put("/v1/model-settings")
    async def save_model_settings(request: Request, owner: Owner):
        patch = await _read_model_patch(request)
        return {"data": await runtime.model_settings.save(owner, patch)}

    @app.get("/v1/models")
    async def models(owner: Owner, role: Literal["main", "worker"] = "main"):
        return {"data": await runtime.model_settings.models(owner, role)}

    @app.post("/v1/models")
    async def probe_models(request: Request, owner: Owner):
        patch = await _read_model_patch(request)
        if (
            not isinstance(patch, dict)
            or set(patch) - {"role", "configuration"}
            or patch.get("role") not in {"main", "worker"}
            or (
                patch.get("configuration") is not None
                and not isinstance(patch["configuration"], dict)
            )
        ):
            raise DomainError("INVALID_MODEL_CONFIG")
        return {
            "data": await runtime.model_settings.models(
                owner, patch["role"], patch.get("configuration")
            )
        }
