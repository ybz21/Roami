"""Local CLI for frozen suites, daily experiments and inspectable RSI reports."""

import argparse
import asyncio
import json
import platform
from datetime import datetime
from pathlib import Path
from zoneinfo import ZoneInfo

from roami_agent.protocol.errors import DomainError
from roami_agent.server.configuration import Settings
from roami_rsi.domain.contracts import digest, require
from roami_rsi.domain.policy import BOUNDS, next_candidate
from roami_rsi.evaluation.contracts import load_suite
from roami_rsi.evaluation.daily_suite import assemble_daily, daily_coverage
from roami_rsi.evaluation.execution.executors import (
    NativeFilesExecutor,
)
from roami_rsi.evaluation.protocol_suite import protocol_suite
from roami_rsi.evaluation.sampling import catalog_readiness, import_finqa
from roami_rsi.integrations.artifact_files import private_json
from roami_rsi.integrations.json_documents import load_json
from roami_rsi.integrations.source_identity import implementation_hash
from roami_rsi.persistence.ledger import Ledger
from roami_rsi.workflows.cycle import run_cycle, watch


def resolve(base, value):
    path = Path(value).expanduser()
    return path.resolve() if path.is_absolute() else (base / path).resolve()


async def execute(args, *, runtime_factory):
    if args.command == "quarantine-operation":
        from roami_rsi.persistence.operation_accounting import quarantine_operation

        return quarantine_operation(
            Ledger(args.ledger),
            args.owner,
            args.operation,
            reason=args.reason,
            evidence=args.evidence,
        )
    if args.command == "configure-review-publication":
        from roami_rsi.integrations.github_client import configure_publication

        return configure_publication(
            args.ledger.parent, args.owner, load_json(args.config, maximum=65536)
        )
    if args.command == "configure-artifact-review":
        from roami_rsi.evaluation.artifact_review import (
            ArtifactReviewer,
            private_document,
        )

        profile = private_document(args.profile)
        certificate = private_document(args.certificate)
        spending = certificate.get("spending_policy", "frozen_protocol")
        require(spending in {"frozen_protocol", "shared_model_daily"})
        shared = spending == "shared_model_daily"
        settings = Settings()
        if shared:
            from roami_agent.protocol.model_routes import ModelRoute, settings_with_route

            require("model_page_output_tokens" in certificate)
            cap = certificate["model_page_output_tokens"]
            require(cap is None or (type(cap) is int and cap > 0))
            routes = certificate.get("model_page_routes")
            require(
                isinstance(routes, dict) and set(routes) == {"main", "worker"},
                "RSI_ARTIFACT_CALIBRATION_CHANGED",
            )
            # Offline installation checks the certified snapshot; live loading checks node settings.
            for role in ("main", "worker"):
                route = ModelRoute.worker(routes[role], settings.route("main"))
                settings = settings_with_route(settings, role, route)
            require(cap == settings.route("main").parameters.get("max_tokens"))
        reviewer = ArtifactReviewer(
            settings,
            {**profile, "certificate": certificate},
            shared_daily_limit=shared,
        )
        directory = args.ledger.parent / "artifact-review" / digest(args.owner)[:24]
        directory.mkdir(parents=True, exist_ok=True, mode=0o700)
        require(not directory.is_symlink() and directory.stat().st_mode & 0o077 == 0)
        certificate_name = "calibration-" + reviewer.calibration_id + ".json"
        if not (directory / certificate_name).exists():
            private_json(directory / certificate_name, certificate)
        private_json(directory / "profile.json", {**profile, "certificate_file": certificate_name})
        return {
            "configured": True,
            "profile_hash": reviewer.content_hash,
            "calibration_id": reviewer.calibration_id,
            "path": str(directory / "profile.json"),
        }
    if args.command == "calibrate-artifacts":
        from roami_agent.providers.factory import configured_provider
        from roami_rsi.entrypoints.node_models import node_model_settings
        from roami_rsi.evaluation.artifact_review import (
            calibrate_artifacts,
            private_document,
        )

        return await calibrate_artifacts(
            await node_model_settings(args.agent_config, args.data_root),
            private_document(args.profile),
            private_document(args.anchors),
            args.output,
            provider_factory=configured_provider,
            shared_daily_limit=True,
            provider_mode="live_models",
        )
    if args.command == "import-gaia-course":
        from roami_rsi.evaluation.benchmarks.gaia_tasks import import_gaia_course

        suite = import_gaia_course(args.source)
        private_json(args.output, suite)
        return {
            "suite": suite["id"],
            "hash": suite["content_hash"],
            "cases": 1,
            "gated_corpus_accessed": False,
            "official_leaderboard_comparable": False,
        }
    if args.command == "import-company-stock":
        from roami_rsi.evaluation.benchmarks.stock_tasks import import_stock

        suite = import_stock(
            args.source_dir, image=args.image, raw_source=args.raw_source, revision=args.revision
        )
        private_json(args.output, suite)
        return {"suite_hash": suite["content_hash"], "cases": len(suite["cases"])}
    if args.command == "import-company":
        from roami_rsi.evaluation.benchmarks.company_tasks import import_company

        suite = import_company(
            args.source_dir,
            args.snapshot,
            images=load_json(args.images),
            revision=args.revision,
            snapshot_revision=args.snapshot_revision,
        )
        private_json(args.output, suite)
        return {
            "suite": suite["id"],
            "hash": suite["content_hash"],
            "cases": 1,
            "artifact_review_required": True,
            "official_leaderboard_comparable": False,
        }
    if args.command == "import-long-memory":
        from roami_rsi.evaluation.benchmarks.long_memory import import_long_memory

        suite = import_long_memory(
            args.questions,
            args.haystacks,
            args.trajectories,
            args.verifier,
            revision=args.revision,
            code_revision=args.code_revision,
        )
        private_json(args.output, suite)
        return {
            "suite": suite["id"],
            "hash": suite["content_hash"],
            "cases": 1,
            "official_leaderboard_comparable": False,
            "scope": "complete_textual_haystack_not_persisted_memory",
        }
    if args.command == "import-slides":
        from roami_rsi.evaluation.benchmarks.slide_tasks import import_slides

        suite = import_slides(
            args.metadata, args.materials, revision=args.revision, data_revision=args.data_revision
        )
        private_json(args.output, suite)
        return {
            "suite": suite["id"],
            "hash": suite["content_hash"],
            "cases": 1,
            "official_leaderboard_comparable": False,
            "scope": "slide_state_not_gui",
        }

    if args.command == "import-swe":
        from roami_rsi.evaluation.benchmarks.swe_tasks import import_swe

        records = load_json(args.source, maximum=100000000)
        rows = [r for r in records if r["instance_id"] == args.instance_id]
        require(len(rows) == 1, "RSI_SOURCE_TASK_REQUIRED")
        suite = await import_swe(rows[0], revision=args.revision)
        private_json(args.output, suite)
        return {
            "suite": suite["id"],
            "hash": suite["content_hash"],
            "cases": 1,
            "official_leaderboard_comparable": False,
        }

    if args.command == "import-media":
        from roami_rsi.evaluation.benchmarks.media_tasks import import_media

        suite = import_media(
            args.source_dir,
            args.archive,
            kind=args.kind,
            revision=args.revision,
            data_revision=args.data_revision,
        )
        private_json(args.output, suite)
        return {
            "suite": suite["id"],
            "hash": suite["content_hash"],
            "cases": 1,
            "official_leaderboard_comparable": False,
        }
    if args.command == "import-data-analysis":
        from roami_rsi.evaluation.benchmarks.data_analysis import import_data_analysis

        suite = import_data_analysis(
            args.metadata,
            args.archive,
            group_id=args.group_id,
            question_id=args.question_id,
            revision=args.revision,
            upstream_revision=args.upstream_revision,
        )
        private_json(args.output, suite)
        return {
            "suite": suite["id"],
            "hash": suite["content_hash"],
            "cases": 1,
            "official_leaderboard_comparable": False,
        }
    if args.command == "import-vectorization":
        from roami_rsi.evaluation.benchmarks.vectorization import import_vectorization

        suite = import_vectorization(args.source_dir, revision=args.revision)
        private_json(args.output, suite)
        return {
            "suite": suite["id"],
            "hash": suite["content_hash"],
            "cases": 1,
            "official_leaderboard_comparable": False,
        }
    if args.command in {"register-suite", "evaluation-config", "evaluation-status"}:
        from roami_rsi.persistence.control import ImprovementControl

        control = ImprovementControl(Ledger(args.ledger))
        if args.command == "register-suite":
            return control.register_suite(args.owner, args.source)
        if args.command == "evaluation-status":
            return {
                "preferences": control.preferences(args.owner),
                "catalog": control.catalog(args.owner),
                "requests": control.requests(args.owner),
            }
        return control.save(args.owner, load_json(args.config, maximum=65536))
    if args.command == "import-terminal":
        from roami_rsi.evaluation.benchmarks.terminal_tasks import import_terminal

        suite = import_terminal(args.source_dir, task_id=args.task_id, revision=args.revision)
        private_json(args.output, suite)
        return {
            "suite": suite["id"],
            "hash": suite["content_hash"],
            "cases": 1,
            "official_leaderboard_comparable": False,
        }
    if args.command == "import-spreadsheet":
        from roami_rsi.evaluation.benchmarks.spreadsheet import import_spreadsheet

        suite = import_spreadsheet(
            args.metadata,
            args.source,
            args.golden,
            revision=args.revision,
            upstream_revision=args.upstream_revision,
        )
        private_json(args.output, suite)
        return {
            "suite": suite["id"],
            "hash": suite["content_hash"],
            "cases": 1,
            "official_leaderboard_comparable": False,
        }
    if args.command == "assemble-daily":
        suite = assemble_daily(args.id, [load_suite(p) for p in args.suite])
        private_json(args.output, suite)
        return {"suite": suite["id"], "hash": suite["content_hash"], **daily_coverage(suite)}
    if args.command == "register-machine":
        from roami_rsi.persistence.control import ImprovementControl

        return ImprovementControl(Ledger(args.ledger)).register_machine(
            args.owner, load_json(args.config, maximum=65536)
        )
    if args.command.startswith("research-"):
        from roami_rsi.persistence.research_repository import ResearchRepository

        workflow = ResearchRepository(Ledger(args.ledger))
        if args.command == "research-config":
            return workflow.configure(args.owner, load_json(args.config, maximum=65536))
        if args.command == "research-resume":
            return workflow.resume(args.owner, args.action)
        return workflow.snapshot(args.owner)
    if args.command == "smoke":
        root = args.output_root.resolve()
        root.mkdir(parents=True, exist_ok=True, mode=0o700)
        suite = protocol_suite()
        return await run_cycle(
            ledger=Ledger(root / "ledger.sqlite3"),
            owner="rsi-smoke",
            day=datetime.now(ZoneInfo("Asia/Shanghai")).date().isoformat(),
            suite=suite,
            machine={
                "id": "local-protocol",
                "cache_mode": "cold",
                "environment_hash": digest(platform.uname()._asdict()),
            },
            executor=NativeFilesExecutor(Settings(), runtime_factory=runtime_factory, fixture=True),
            baseline={},
            candidate={"memory_recall_limit": 4},
            output_root=root / "runs",
            daily_tokens=0,
            daily_episodes=0,
        )
    if args.command == "import-finance":
        suite = import_finqa(
            args.source,
            revision=args.revision,
            source_split=args.split,
            count=args.count,
            seed=args.seed,
            conversational=args.conversational,
        )
        private_json(args.output, suite)
        return {
            "suite": suite["id"],
            "cases": len(suite["cases"]),
            "hash": suite["content_hash"],
            "output": str(args.output),
            "official_leaderboard_comparable": False,
        }
    if args.command == "readiness":
        return catalog_readiness(
            load_json(args.bank),
            load_json(args.plan),
            [load_suite(p) for p in args.suite],
        )
    if args.command == "report":
        ledger = Ledger(args.ledger)
        return ledger.get(args.owner, args.cycle) if args.cycle else ledger.list(args.owner)
    if args.command == "recover":
        return {
            "interrupted": Ledger(args.ledger).recover(args.owner, stale_seconds=args.stale_seconds)
        }

    config = load_json(args.config, maximum=65536)
    base = args.config.resolve().parent
    require(config.get("schema_version") == 1)
    suite = load_suite(resolve(base, config["suite"]))
    root = resolve(base, config["output_root"])
    require(not root.exists() or not root.is_symlink(), "RSI_PRIVATE_OUTPUT_REQUIRED")
    root.mkdir(parents=True, exist_ok=True, mode=0o700)
    require(root.stat().st_mode & 0o077 == 0, "RSI_PRIVATE_OUTPUT_REQUIRED")
    ledger = Ledger(resolve(base, config["ledger"]))
    machine = config["machine"]
    require(isinstance(machine["id"], str) and bool(machine["id"]))
    mode = machine.get("mode")
    require(mode != "external", "RSI_SHARED_MODEL_GATEWAY_REQUIRED")
    if mode in {"native_files", "protocol_fixture"}:
        from roami_rsi.entrypoints.node_models import node_model_settings

        settings = (
            await node_model_settings(
                resolve(base, config["model_config"]), resolve(base, config["data_root"])
            )
            if mode == "native_files"
            else Settings()
        )
        require(
            mode != "native_files" or bool(settings.endpoint and settings.model),
            "MODEL_NOT_CONFIGURED",
        )
        ledger.shared_daily_limit = mode == "native_files"
        executor = NativeFilesExecutor(
            settings,
            runtime_factory=runtime_factory,
            fixture=mode == "protocol_fixture",
            shared_daily_limit=mode == "native_files",
            review_replies=mode == "native_files",
        )
        machine = dict(
            machine,
            environment_hash=digest(
                {
                    "system": platform.system(),
                    "machine": platform.machine(),
                    "python": platform.python_version(),
                    "release": platform.release(),
                    "operator_fingerprint": machine.get("environment_hash"),
                }
            ),
        )
    else:
        raise DomainError("RSI_MACHINE_MODE")
    budgets = {"tokens": 0, "episodes": 0}
    baseline = (
        {key: getattr(settings, key) for key in BOUNDS}
        if mode in {"native_files", "protocol_fixture"}
        else {}
    )
    baseline.update(config.get("baseline", {}))

    async def run(day):
        if args.command == "watch":
            require(
                len(suite["cases"]) == 60
                and not any(c["layer"] == "smoke" for c in suite["cases"]),
                "RSI_FORMAL_SUITE_INCOMPLETE",
            )
        existing = [
            c
            for c in ledger.list(config["owner"], 100)
            if c["day"] == day and c["machine_id"] == machine["id"]
        ]
        if existing:
            return {
                "admitted": False,
                "cycle_id": existing[0]["id"],
                "reason": "machine_day_already_recorded",
            }
        candidate = {**baseline, **config.get("candidate", {})}
        if config.get("auto_candidates", False):
            require(
                all(c["split"] == "development" for c in suite["cases"]),
                "RSI_SEARCH_DEVELOPMENT_ONLY",
            )
            reports = [
                c["report"]
                for c in ledger.list(config["owner"], 100)
                if c["state"] == "completed"
                and c["report"].get("suite_hash") == suite["content_hash"]
                and c["report"].get("machine_hash") == digest(machine)
                and c["report"].get("model_hash") == executor.model_hash
                and c["report"].get("implementation_hash") == implementation_hash()
            ]
            candidate = next_candidate(baseline, reports) or baseline
        result = await run_cycle(
            ledger=ledger,
            owner=config["owner"],
            day=day,
            suite=suite,
            machine=machine,
            executor=executor,
            baseline=baseline,
            candidate=candidate,
            output_root=root,
            daily_tokens=budgets["tokens"],
            daily_episodes=budgets["episodes"],
            seed=config.get("seed", 20261023),
            paired=config.get("paired", True),
        )
        if args.command == "watch":
            print(json.dumps(result, ensure_ascii=False), flush=True)
        return result

    timezone = config.get("timezone", "Asia/Shanghai")
    if args.command == "watch":
        # Recover explicit stale leases once, never reissue their in-flight episodes.
        ledger.recover(config["owner"], stale_seconds=7200)
        await watch(run, timezone=timezone, hour=config.get("hour", 3))
        return None
    return await run(datetime.now(ZoneInfo(timezone)).date().isoformat())


def main(*, runtime_factory=None):
    if runtime_factory is None:
        from roami_agent.app import Runtime

        runtime_factory = Runtime
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    p = commands.add_parser("quarantine-operation")
    p.add_argument("--ledger", required=True, type=Path)
    p.add_argument("--owner", required=True)
    p.add_argument("--operation", required=True)
    p.add_argument("--reason", required=True)
    p.add_argument("--evidence", required=True, type=Path)
    p = commands.add_parser("ui")
    p.add_argument("--data-root", type=Path, default=Path.home() / ".roami")
    p.add_argument("--config", type=Path, default=None)
    p.add_argument("--ui-dir", type=Path, default=None)
    p.add_argument("--host", default="127.0.0.1")
    p.add_argument("--port", type=int, default=13580)
    p.add_argument("--no-workers", action="store_true")
    p = commands.add_parser("smoke")
    p.add_argument("--output-root", required=True, type=Path)
    for name in ("cycle", "watch"):
        p = commands.add_parser(name)
        p.add_argument("--config", required=True, type=Path)
    p = commands.add_parser("import-finance")
    p.add_argument("--source", required=True, type=Path)
    p.add_argument("--revision", required=True)
    p.add_argument("--split", required=True, choices=("train", "dev", "test"))
    p.add_argument("--conversational", action="store_true")
    p.add_argument("--count", type=int, default=3)
    p.add_argument("--seed", type=int, default=20261023)
    p.add_argument("--output", required=True, type=Path)
    p = commands.add_parser("import-spreadsheet")
    for name in ("metadata", "source", "golden", "output"):
        p.add_argument("--" + name, required=True, type=Path)
    p.add_argument("--revision", required=True)
    p.add_argument("--upstream-revision", required=True)
    p = commands.add_parser("import-terminal")
    p.add_argument("--source-dir", required=True, type=Path)
    p.add_argument("--task-id", required=True, choices=("cancel-async-tasks", "db-wal-recovery"))
    p.add_argument("--revision", required=True)
    p.add_argument("--output", required=True, type=Path)
    p = commands.add_parser("readiness")
    p.add_argument("--bank", required=True, type=Path)
    p.add_argument("--plan", required=True, type=Path)
    p.add_argument("--suite", action="append", default=[], type=Path)
    p = commands.add_parser("assemble-daily")
    p.add_argument("--id", required=True)
    p.add_argument("--suite", action="append", required=True, type=Path)
    p.add_argument("--output", required=True, type=Path)
    for name in ("report", "recover"):
        p = commands.add_parser(name)
        p.add_argument("--ledger", required=True, type=Path)
        p.add_argument("--owner", required=True)
        if name == "report":
            p.add_argument("--cycle")
        else:
            p.add_argument("--stale-seconds", type=int, default=7200)
    for name in ("research-config", "research-status", "research-resume", "register-machine"):
        p = commands.add_parser(name)
        p.add_argument("--ledger", required=True, type=Path)
        p.add_argument("--owner", required=True)
        if name in {"research-config", "register-machine"}:
            p.add_argument("--config", required=True, type=Path)
        if name == "research-resume":
            p.add_argument("--action", required=True)
    p = commands.add_parser("import-data-analysis")
    for name in ("metadata", "archive", "output"):
        p.add_argument("--" + name, required=True, type=Path)
    for name in ("group-id", "question-id", "revision", "upstream-revision"):
        p.add_argument("--" + name, required=True)
    p = commands.add_parser("import-vectorization")
    p.add_argument("--source-dir", required=True, type=Path)
    p.add_argument("--revision", required=True)
    p.add_argument("--output", required=True, type=Path)
    p = commands.add_parser("configure-review-publication")
    p.add_argument("--ledger", type=Path, required=True)
    p.add_argument("--owner", required=True)
    p.add_argument("--config", type=Path, required=True)
    p = commands.add_parser("configure-artifact-review")
    for name in ("ledger", "profile", "certificate"):
        p.add_argument("--" + name, type=Path, required=True)
    p.add_argument("--owner", required=True)
    p = commands.add_parser("calibrate-artifacts")
    for name in ("profile", "anchors", "output"):
        p.add_argument("--" + name, type=Path, required=True)
    p.add_argument("--agent-config", type=Path, required=True)
    p.add_argument("--data-root", type=Path, required=True)
    p.add_argument("--token-limit", type=int, help=argparse.SUPPRESS)
    p = commands.add_parser("import-gaia-course")
    p.add_argument("--source", required=True, type=Path)
    p.add_argument("--output", required=True, type=Path)
    p = commands.add_parser("import-company-stock")
    p.add_argument("--source-dir", type=Path, required=True)
    p.add_argument("--image", required=True)
    p.add_argument("--raw-source", type=Path, required=True)
    p.add_argument("--revision", required=True)
    p.add_argument("--output", type=Path, required=True)
    p = commands.add_parser("import-company")
    for name in ("source-dir", "snapshot", "images", "output"):
        p.add_argument("--" + name, required=True, type=Path)
    for name in ("revision", "snapshot-revision"):
        p.add_argument("--" + name, required=True)
    p = commands.add_parser("import-long-memory")
    for name in ("questions", "haystacks", "trajectories", "verifier", "output"):
        p.add_argument("--" + name, required=True, type=Path)
    for name in ("revision", "code-revision"):
        p.add_argument("--" + name, required=True)
    p = commands.add_parser("import-slides")
    for name in ("metadata", "materials", "output"):
        p.add_argument("--" + name, required=True, type=Path)
    for name in ("revision", "data-revision"):
        p.add_argument("--" + name, required=True)
    p = commands.add_parser("import-swe")
    for name in ("source", "output"):
        p.add_argument("--" + name, required=True, type=Path)
    p.add_argument("--instance-id", required=True)
    p.add_argument("--revision", required=True)
    p = commands.add_parser("import-media")
    for name in ("source-dir", "archive", "output"):
        p.add_argument("--" + name, required=True, type=Path)
    p.add_argument("--kind", required=True, choices=("assembly", "repair"))
    p.add_argument("--revision", required=True)
    p.add_argument("--data-revision", required=True)
    for name in ("register-suite", "evaluation-config", "evaluation-status"):
        p = commands.add_parser(name)
        p.add_argument("--ledger", required=True, type=Path)
        p.add_argument("--owner", required=True)
        if name == "register-suite":
            p.add_argument("--source", required=True, type=Path)
        elif name == "evaluation-config":
            p.add_argument("--config", required=True, type=Path)
    args = parser.parse_args()
    if args.command == "ui":
        from roami_rsi.entrypoints.offline_server import serve_offline_ui

        serve_offline_ui(
            data_root=args.data_root,
            config=args.config,
            ui_dir=args.ui_dir,
            host=args.host,
            port=args.port,
            runtime_factory=runtime_factory,
            manage_workers=not args.no_workers,
        )
        return
    try:
        result = asyncio.run(execute(args, runtime_factory=runtime_factory))
        if result is not None:
            print(json.dumps(result, ensure_ascii=False, indent=2, allow_nan=False))
    except (DomainError, OSError, KeyError, TypeError, ValueError) as error:
        print(
            json.dumps(
                {"error": error.code if isinstance(error, DomainError) else "RSI_INVALID_INPUT"}
            )
        )
        raise SystemExit(1) from None
