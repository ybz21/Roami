"""Unprivileged container entry; no grader inputs or provider keys are mounted."""

import asyncio
import json
import os
from dataclasses import replace
from pathlib import Path

import httpx

from roami_agent.protocol.image_limits import ImageLimits
from roami_agent.protocol.model_routes import settings_with_route
from roami_agent.providers.factory import configured_provider
from roami_agent.providers.model_bridge_transport import PrivateModelBridgeTransport
from roami_agent.server.configuration import Settings
from roami_rsi.domain.contracts import require
from roami_rsi.evaluation.execution.container_context import (
    context_settings,
    instruction_settings,
)
from roami_rsi.evaluation.execution.executors import NativeFilesExecutor
from roami_rsi.integrations.artifact_files import private_json


def container_settings(request):
    settings = Settings(
        endpoint="http://localhost/v1/main",
        model="main",
        key_env="RSI_NO_PROVIDER_KEY",
        worker_model="worker",
        model_retries=0,
    )
    if request.get("shared_daily_limit") is True:
        settings = context_settings(settings, request.get("model_context"))
    if "role_instructions" in request:
        settings = instruction_settings(settings, request["role_instructions"])
    # Main input changes must not enable an unspecified Worker's fallback route.
    settings = settings_with_route(settings, "worker", settings.route("worker"))
    for role in ("main", "worker"):
        image_input = request.get(role + "_image_input")
        if image_input is None:
            continue
        require(
            isinstance(image_input, dict)
            and set(image_input) == {"enabled", "limits"}
            and type(image_input["enabled"]) is bool,
            "RSI_CONTAINER_MODEL_INPUT_INVALID",
        )
        ImageLimits.configured(image_input["limits"])
        route = settings.route(role)
        settings = settings_with_route(
            settings,
            role,
            replace(
                route,
                capabilities={**route.capabilities, "images": image_input["enabled"]},
                image_limits=image_input["limits"],
            ),
        )
    return settings


async def main(*, runtime_factory):
    Path.home().mkdir(parents=True, exist_ok=True)
    request = json.loads(Path("/state/request.json").read_text())
    case = request["case"]
    case.update(
        files={},
        judge={"kind": "rubric"},
        counts_as_delivery=True,
        layer="authored_real",
        split="development",
        category="CONTAINER",
    )
    settings = container_settings(request)

    # Configure each provider with a separate Unix-socket transport to the host's budget gateway.
    def via_gateway(settings_, role):
        actual = "main" if role == "main" else "worker"
        route = settings_.route(actual)
        route = replace(route, endpoint="http://localhost/v1/" + role, name=actual)
        client = httpx.AsyncClient(
            transport=PrivateModelBridgeTransport("/model/gateway.sock"),
            timeout=httpx.Timeout(case["limits"]["seconds"], connect=10),
        )
        return configured_provider(
            settings_with_route(settings_, actual, route), actual, client=client
        )

    executor = NativeFilesExecutor(
        settings,
        runtime_factory=runtime_factory,
        allow_shell=True,
        allow_tasks=True,
        workspace=Path("/workspace"),
        settle_maintenance=True,
        provider_factory=via_gateway,
        shared_daily_limit=request.get("shared_daily_limit") is True,
        review_replies=True,
    )
    result = await executor.run(case, request["policy"], Path("/state"))
    private_json(Path("/state/response.json"), result)


def run(*, runtime_factory):
    if os.environ.get("ROAMI_RSI_CONTAINER") != "1":
        raise SystemExit("RSI_CONTAINER_REQUIRED")
    asyncio.run(main(runtime_factory=runtime_factory))
