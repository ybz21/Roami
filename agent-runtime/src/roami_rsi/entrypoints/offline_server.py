"""Standalone offline HTTP server for running RSI cases and inspecting results."""

from contextlib import asynccontextmanager
from pathlib import Path
from types import SimpleNamespace

import uvicorn
from fastapi import FastAPI, Request
from fastapi.responses import FileResponse, JSONResponse
from fastapi.staticfiles import StaticFiles

from roami_agent.protocol.errors import DomainError
from roami_agent.providers.factory import configured_provider
from roami_agent.server.configuration import Settings
from roami_rsi.entrypoints.http import mount_routes
from roami_rsi.entrypoints.node_models import node_model_settings
from roami_rsi.service import ImprovementStatus
from roami_rsi.workflows.pipeline_reports import PipelineReportWorker
from roami_rsi.workflows.research_worker import ResearchWorker
from roami_rsi.workflows.worker import EvaluationWorker


class _SettingsHolder:
    def __init__(self, current: Settings):
        self.current = current


def _provider(settings: Settings, role: str):
    actual = "main" if role in {"main", "artifact_a"} else "worker"
    return configured_provider(settings, actual)


async def _load_settings(config: Path, data_root: Path) -> Settings:
    try:
        return await node_model_settings(config, data_root)
    except DomainError:
        return Settings.load(config)


def create_offline_app(
    data_root: Path,
    *,
    config: Path | None = None,
    ui_dir: Path | None = None,
    runtime_factory=None,
    manage_workers: bool = True,
    owner: str = "local",
) -> FastAPI:
    config_path = config or (data_root / "agent.toml")
    holder = _SettingsHolder(Settings.load(config_path))
    service = ImprovementStatus(data_root)
    service.ledger.shared_daily_limit = True
    service.provider_factory = _provider
    service.research.provider_factory = _provider
    host_runtime = SimpleNamespace(settings=holder)

    @asynccontextmanager
    async def lifespan(_app: FastAPI):
        holder.current = await _load_settings(config_path, data_root)
        if manage_workers:
            factory = runtime_factory
            if factory is None:
                from roami_agent.app import Runtime

                factory = Runtime
            service.worker = EvaluationWorker(host_runtime, service, runtime_factory=factory)
            await service.worker.start()
            service.research_worker = ResearchWorker(host_runtime, service)
            await service.research_worker.start()
            service.report_worker = PipelineReportWorker(service, settings=lambda: holder.current)
            await service.report_worker.start()
        try:
            yield
        finally:
            if service.report_worker:
                await service.report_worker.close()
            if service.research_worker:
                await service.research_worker.close()
            if service.worker:
                await service.worker.close()

    app = FastAPI(title="Roami RSI Offline Case Runner", lifespan=lifespan)

    @app.exception_handler(DomainError)
    async def domain_error_handler(_request: Request, exc: DomainError):
        return JSONResponse(status_code=exc.status, content={"error": {"code": exc.code}})

    @app.middleware("http")
    async def rewrite_offline_api(request: Request, call_next):
        scope = request.scope
        path = scope.get("path", "")
        if path.startswith("/api/agent/improvement"):
            scope["path"] = "/v1" + path[len("/api/agent") :]
            headers = list(scope.get("headers") or [])
            if not any(key.lower() == b"x-roami-owner" for key, _ in headers):
                headers.append((b"x-roami-owner", owner.encode("utf-8")))
            scope["headers"] = headers
        return await call_next(request)

    mount_routes(app, service, current_settings=lambda: holder.current)

    @app.get("/api/auth/status")
    async def auth_status():
        return {"ok": True, "authenticated": True, "authRequired": False, "needSetup": False}

    @app.get("/api/preferences")
    async def preferences():
        return {"data": {"language": "zh-CN", "theme": "dark"}}

    @app.get("/api/version")
    async def version():
        return {"data": {"version": "offline-rsi", "repo": "ybz21/Roami"}}

    if ui_dir is not None and ui_dir.is_dir():
        assets = ui_dir / "assets"
        if assets.is_dir():
            app.mount("/assets", StaticFiles(directory=assets), name="assets")
        entry = ui_dir / "rsi.html"
        if not entry.is_file():
            entry = ui_dir / "index.html"

        @app.get("/")
        async def index():
            return FileResponse(entry)

        @app.get("/{full_path:path}")
        async def spa_fallback(full_path: str):
            candidate = (ui_dir / full_path).resolve()
            if candidate.is_file() and candidate.is_relative_to(ui_dir.resolve()):
                return FileResponse(candidate)
            return FileResponse(entry)

    return app


def serve_offline_ui(
    *,
    data_root: Path,
    config: Path | None = None,
    ui_dir: Path | None = None,
    host: str = "127.0.0.1",
    port: int = 13580,
    runtime_factory=None,
    manage_workers: bool = True,
):
    app = create_offline_app(
        data_root,
        config=config,
        ui_dir=ui_dir,
        runtime_factory=runtime_factory,
        manage_workers=manage_workers,
    )
    uvicorn.run(app, host=host, port=port, log_level="info")
