"""Private development RSI routes mounted by the Agent composition root."""

import asyncio
import json
from collections.abc import Callable

from fastapi import FastAPI, Query, Request

from roami_agent.protocol.errors import DomainError
from roami_agent.server.configuration import Settings
from roami_agent.server.http import Owner
from roami_agent.server.model_settings import ModelSettings
from roami_rsi.service import ImprovementStatus


def mount_routes(
    app: FastAPI, service: ImprovementStatus, *, current_settings: Callable[[], Settings]
):
    @app.get("/v1/improvement/cycles")
    async def improvement_cycles(owner: Owner, limit: int = Query(default=20, ge=1, le=100)):
        return {"data": await service.list(owner, limit)}

    @app.get("/v1/improvement/cycles/{cycle_id}")
    async def improvement_cycle(cycle_id: str, owner: Owner):
        return {"data": await service.get(owner, cycle_id)}

    async def improvement_payload(request):
        body = bytearray()
        async for chunk in request.stream():
            body.extend(chunk)
            if len(body) > 8192:
                raise DomainError("RSI_PAYLOAD_TOO_LARGE", 413)
        try:
            result = json.loads(body)
        except (ValueError, RecursionError):
            raise DomainError("RSI_INVALID_REQUEST") from None
        if not isinstance(result, dict):
            raise DomainError("RSI_INVALID_REQUEST")
        return result

    @app.get("/v1/improvement")
    async def improvement_overview(owner: Owner):
        return {"data": await service.overview(owner)}

    @app.put("/v1/improvement/pipeline/settings")
    async def pipeline_settings(request: Request, owner: Owner):
        from roami_rsi.integrations.github_client import publication_profile

        ModelSettings.owner(owner)
        payload = await improvement_payload(request)
        if (
            payload.get("auto_publish")
            and publication_profile(service.ledger.path.parent, owner) is None
        ):
            raise DomainError("RSI_PUBLICATION_SETUP_REQUIRED")
        return {"data": await asyncio.to_thread(service.runs.configure, owner, payload)}

    @app.post("/v1/improvement/pipeline/requests")
    async def pipeline_request(request: Request, owner: Owner):
        from roami_rsi.workflows.pipeline_runner import enqueue_diagnostic

        ModelSettings.owner(owner)
        value = await asyncio.to_thread(
            enqueue_diagnostic,
            service,
            owner,
            await improvement_payload(request),
            current_settings(),
        )
        service.wakeup.set()
        return {"data": value}

    @app.get("/v1/improvement/cases")
    async def improvement_case_catalog(owner: Owner):
        from roami_rsi.presentation.run_results import catalog_view

        ModelSettings.owner(owner)
        return {"data": await asyncio.to_thread(catalog_view)}

    @app.get("/v1/improvement/pipeline/runs/{run_id}/results")
    async def pipeline_results(run_id: str, owner: Owner):
        from roami_rsi.presentation.run_results import results_view

        return {"data": await asyncio.to_thread(results_view, service.runs, owner, run_id)}

    @app.get("/v1/improvement/pipeline/runs/{run_id}")
    async def pipeline_run(run_id: str, owner: Owner):
        return {"data": await asyncio.to_thread(service.runs.get, owner, run_id)}

    @app.get("/v1/improvement/pipeline/runs/{run_id}/artifacts/{artifact_id}")
    async def pipeline_artifact(run_id: str, artifact_id: str, owner: Owner):
        return {
            "data": await asyncio.to_thread(service.runs.read_artifact, owner, run_id, artifact_id)
        }

    @app.post("/v1/improvement/pipeline/runs/{run_id}/resume")
    async def pipeline_resume(run_id: str, owner: Owner):
        ModelSettings.owner(owner)
        return {"data": await asyncio.to_thread(service.runs.resume, owner, run_id)}

    @app.post("/v1/improvement/pipeline/runs/{run_id}/publish")
    async def pipeline_publish(run_id: str, owner: Owner):
        from roami_rsi.workflows.pipeline_reports import publish_run_issue

        ModelSettings.owner(owner)
        records = service.runs
        value = await asyncio.to_thread(records.get, owner, run_id)
        plan = next((a for a in value["artifacts"] if a["name"] == "issue-plan.json"), None)
        if plan is None or not any(a["name"] == "review.md" for a in value["artifacts"]):
            raise DomainError("RSI_REVIEW_REPORT_UNAVAILABLE")
        body = await asyncio.to_thread(records.read_artifact, owner, run_id, plan["id"])
        receipt = await publish_run_issue(records, owner, run_id, json.loads(body["text"]))
        records.node(owner, run_id, "issue", "succeeded")
        if value["mode"] in {"diagnostic", "imported"} and value["state"] in {
            "completed",
            "blocked",
        }:
            records.set_state(owner, run_id, "completed")
        return {"data": receipt}

    @app.get("/v1/improvement/research")
    async def improvement_research(owner: Owner):
        return {"data": await asyncio.to_thread(service.research.snapshot, owner)}

    @app.put("/v1/improvement/research")
    async def improvement_experiment_settings(request: Request, owner: Owner):
        ModelSettings.owner(owner)
        value = await asyncio.to_thread(
            service.research.configure_experiment,
            owner,
            await improvement_payload(request),
        )
        service.wakeup.set()
        return {"data": value}

    @app.post("/v1/improvement/preview")
    async def improvement_preview(owner: Owner):
        from roami_rsi.presentation.experiment_preview import preview

        ModelSettings.owner(owner)
        return {"data": await asyncio.to_thread(preview, service, owner, current_settings())}

    @app.post("/v1/improvement/research/{action_id}/resume")
    async def improvement_research_resume(action_id: str, owner: Owner):
        ModelSettings.owner(owner)
        return {"data": await asyncio.to_thread(service.research.resume, owner, action_id)}

    @app.put("/v1/improvement/preferences")
    async def improvement_preferences(request: Request, owner: Owner):
        ModelSettings.owner(owner)
        value = await asyncio.to_thread(
            service.control.save, owner, await improvement_payload(request)
        )
        service.wakeup.set()
        return {"data": value}

    @app.post("/v1/improvement/machines")
    async def improvement_machine(request: Request, owner: Owner):
        ModelSettings.owner(owner)
        return {
            "data": await asyncio.to_thread(
                service.control.register_machine,
                owner,
                await improvement_payload(request),
                local_only=True,
            )
        }

    @app.post("/v1/improvement/requests")
    async def improvement_request(request: Request, owner: Owner):
        ModelSettings.owner(owner)
        payload = await improvement_payload(request)
        if set(payload) != {"machine_id", "request_key"}:
            raise DomainError("RSI_INVALID_REQUEST")
        result = await asyncio.to_thread(service.control.enqueue, owner, **payload)
        service.wakeup.set()
        return {"data": result}

    @app.post("/v1/improvement/requests/{request_id}/cancel")
    async def cancel_improvement_request(request_id: str, owner: Owner):
        ModelSettings.owner(owner)
        result = await asyncio.to_thread(service.control.cancel, owner, request_id)
        service.wakeup.set()
        return {"data": result}

    @app.post("/v1/improvement/releases")
    async def release_improvement(request: Request, owner: Owner):
        ModelSettings.owner(owner)
        payload = await improvement_payload(request)
        if set(payload) != {"cycle_ids", "expected_seq", "request_key"}:
            raise DomainError("RSI_INVALID_REQUEST")
        return {"data": await asyncio.to_thread(service.releases.publish, owner, **payload)}

    @app.post("/v1/improvement/rollback")
    async def rollback_improvement(request: Request, owner: Owner):
        ModelSettings.owner(owner)
        payload = await improvement_payload(request)
        if not {"expected_seq", "request_key"} <= set(payload) or set(payload) - {
            "expected_seq",
            "request_key",
            "release_id",
        }:
            raise DomainError("RSI_INVALID_REQUEST")
        return {"data": await asyncio.to_thread(service.releases.rollback, owner, **payload)}

    @app.post("/v1/improvement/prepare")
    async def prepare_improvement(owner: Owner):
        ModelSettings.owner(owner)
        from roami_rsi.evaluation.corpus import prepare_corpus

        return {"data": await asyncio.to_thread(prepare_corpus, service, owner)}
