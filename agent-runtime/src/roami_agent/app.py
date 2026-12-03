"Composition root and lifecycle; domain services and adapters are assembled here."

import argparse
import asyncio
import logging
import os
import socket
import stat
import time
from collections.abc import Awaitable, Callable
from functools import partial
from pathlib import Path

import uvicorn

from roami_agent.context.chat_images import ChatImages
from roami_agent.context.maintenance import ContextMaintenance
from roami_agent.context.projection import Context
from roami_agent.context.prompt_builder import PromptBuilder
from roami_agent.context.token_estimate import request_context
from roami_agent.context.vision_inputs import VisionInputs
from roami_agent.context.workflow_instructions import workflow_instructions
from roami_agent.conversation.attachments import Attachments
from roami_agent.conversation.mailbox import TurnMailbox
from roami_agent.conversation.service import ConversationService
from roami_agent.conversation.session_dispatches import SessionDispatches
from roami_agent.conversation.transcript import Conversations
from roami_agent.core.loop import AgentLoop
from roami_agent.dispatch.daily_briefs import DailyBriefs
from roami_agent.dispatch.reminders import Reminders
from roami_agent.dispatch.resource_controls import ResourceControls
from roami_agent.dispatch.resource_leases import ResourceLeases
from roami_agent.dispatch.routing import TaskRouter
from roami_agent.dispatch.runner import TaskDispatcher
from roami_agent.dispatch.scheduler import Scheduler
from roami_agent.dispatch.supervision import failure_delay
from roami_agent.dispatch.swarm_goal_continuation import GoalContinuation
from roami_agent.dispatch.swarm_goal_schedule import GoalSchedule
from roami_agent.dispatch.swarm_member_model_selection import MemberModelSelections
from roami_agent.dispatch.swarm_plans import SwarmPlans
from roami_agent.dispatch.task_sessions import TaskSessions
from roami_agent.dispatch.tasks import Tasks
from roami_agent.executors.browser_driver import BrowserDriver
from roami_agent.executors.desktop_driver import DesktopDriver
from roami_agent.executors.native import NativeExecutor
from roami_agent.executors.native_reconciliation import NativeWorkspaceReconciliation
from roami_agent.executors.roami_cli import CodingExecutor
from roami_agent.executors.targets import TargetDirectory
from roami_agent.memory.jobs import MemoryJobs
from roami_agent.memory.records import Memories
from roami_agent.observability.execution_debug import ExecutionDebug
from roami_agent.observability.execution_traces import ExecutionTraces, origin_turn
from roami_agent.observability.prompt_manifests import PromptManifests
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.improvement import policy_binding
from roami_agent.providers.factory import configured_provider
from roami_agent.providers.live_model import LiveModel
from roami_agent.replies.completion_delivery import render_completion_delivery
from roami_agent.replies.delivery_outbox import DeliveryOutbox
from roami_agent.replies.notification_policy import NotificationPolicy
from roami_agent.replies.notifications import Notifications
from roami_agent.replies.proactive_jobs import ProactiveJobs
from roami_agent.replies.source_review import SourceReplyReview
from roami_agent.server.capability_imports import CapabilityImports
from roami_agent.server.capability_markets import CapabilityMarkets
from roami_agent.server.capability_settings import CapabilitySettings
from roami_agent.server.configuration import Settings
from roami_agent.server.http import create_app as create_agent_app
from roami_agent.server.model_settings import ModelSettings, RuntimeSettings, load_model_settings
from roami_agent.storage.artifact_retention import ArtifactRetention
from roami_agent.storage.artifact_store import ArtifactStore
from roami_agent.storage.database import Database
from roami_agent.storage.native_sessions import NativeSessions
from roami_agent.storage.swarm_members import MEMBER_MODEL_JOB
from roami_agent.storage.task_deliverables import TaskDeliverables
from roami_agent.storage.turn_journal import TurnJournal
from roami_agent.storage.workspace_files import WorkspaceFiles
from roami_agent.tools.artifacts import register_artifact_tools
from roami_agent.tools.browser import register_browser_tools
from roami_agent.tools.cli_commands import CLICommands
from roami_agent.tools.computer import register_computer_tools
from roami_agent.tools.files import register_file_tools
from roami_agent.tools.foundations import register_foundations
from roami_agent.tools.gateway import ToolGateway
from roami_agent.tools.main_catalog import register_main_tools
from roami_agent.tools.market_commands import register_market_commands
from roami_agent.tools.mcp import MCPConnections, validate_servers
from roami_agent.tools.mcp_broker import MCPBroker, node_socket
from roami_agent.tools.professional_capabilities import ProfessionalCapabilities
from roami_agent.tools.publication_catalog import register_publication_tools
from roami_agent.tools.registry import Tools
from roami_agent.tools.reminders import register_reminder_tools
from roami_agent.tools.swarm_catalog import register_swarm_tools
from roami_agent.tools.swarm_goal_catalog import register_swarm_goal_tools
from roami_agent.tools.web_research import register_research_tools
from roami_agent.tools.worker_catalog import add_worker_tools
from roami_agent.tools.workspace_images import WorkspaceImageReads
from roami_okr.authoring_skill import authoring_skill
from roami_okr.command_paths import PROJECT_COMMAND_PATHS
from roami_okr.coordination import daily_guidance
from roami_okr.coordination_catalog import model_catalog
from roami_okr.coordination_catalog import operation as coordination_operation
from roami_okr.coordination_policy import SwarmCoordinationPolicy
from roami_okr.file_scope import ProjectFileScope
from roami_okr.goal_schedule import ProjectGoalSchedule
from roami_okr.http import PROJECT_STATUS_CAPABILITIES, mount_project_conversations
from roami_okr.identity import home_exclusions, project_conversation_identity
from roami_okr.main import swarm_leader
from roami_okr.main_execution import (
    MainExecutions,
    conversation_model_binding,
    project_main_session_ids,
    require_project_provider_available,
)
from roami_okr.main_model_selection import JOB_KIND, MainModelSelections, pending_model_selection
from roami_okr.message_content import OKR_MESSAGE_CONTENT
from roami_okr.native_main_capabilities import NativeMainCapabilities
from roami_okr.native_workspace_queue import native_turn_binding, running_native_mains
from roami_okr.project import confirmed_swarm_roster
from roami_okr.swarm_memory import ProjectSwarmMemory
from roami_okr.swarm_tools import register_swarm_project_tools
from roami_okr.tools import register_project_okr_tools
from roami_rsi.domain.policy import BOUNDS
from roami_rsi.entrypoints.http import mount_routes as mount_rsi_routes
from roami_rsi.service import ImprovementStatus

log = logging.getLogger(__name__)


class Runtime:
    def __init__(
        self,
        database: Database,
        model,
        *,
        settings=None,
        worker_model=None,
        memory_model=None,
        executor=None,
        verifier: Callable[[dict, dict], Awaitable[bool]] | None = None,
        development_rsi=False,
        review_replies=False,
        require_final_tool=False,
        execution_deadline: Callable[[], int | None] | None = None,
    ):
        original_model = model
        model = LiveModel(model)
        self.db, self.model = database, model
        self.settings = RuntimeSettings(settings or Settings())
        self.reconfiguring = False
        self.memory_uses_worker = memory_model is None
        self.worker_model = worker_model or original_model
        self.executor, self.verifier = executor, verifier
        self.conversations = Conversations(
            database, identify=project_conversation_identity, home_exclusions=home_exclusions
        )
        self.tasks = Tasks(
            database,
            self.conversations,
            max_depth=self.settings.max_depth,
        )
        self.artifacts = ArtifactStore(database, max_bytes=self.settings.artifact_max_bytes)
        self.tasks.deliverables = TaskDeliverables(self.artifacts)
        if isinstance(self.executor, CodingExecutor):
            self.executor.artifacts = self.artifacts
        self.attachments = Attachments(database, self.artifacts)
        self.artifact_retention = ArtifactRetention(
            self.artifacts,
            grace_seconds=self.settings.artifact_gc_grace_seconds,
            interval_seconds=self.settings.artifact_gc_interval_seconds,
        )
        self.files = WorkspaceFiles(self.settings, database)
        self.resources = ResourceLeases(database)
        self.controls = ResourceControls(database, self.resources)
        self.memory = Memories(
            database,
            self.settings.memory_timezone,
            cancel_forgotten=self.tasks.cancel_forgotten_in_transaction,
        )
        self.memory_jobs = MemoryJobs(
            database,
            memory_model or self.worker_model,
            self.memory,
            self.memory.daily,
            artifacts=self.artifacts,
            timeout_seconds=lambda: self.settings.route("worker").timeout_seconds,
        )
        self.notifications = Notifications(database)
        self.notification_policy = NotificationPolicy(
            database, timezone_name=self.settings.memory_timezone
        )
        self.reminders = Reminders(database)
        self.briefs = DailyBriefs(
            database,
            self.worker_model,
            timeout=self.settings.brief_timeout_seconds,
        )
        self.deliveries = DeliveryOutbox(database, self.notification_policy)
        self.proactive = ProactiveJobs(
            database,
            self.worker_model,
            self.notification_policy,
            timeout=self.settings.proactive_timeout_seconds,
        )
        self.context = Context(
            database,
            model,
            keep_recent_tokens=self.settings.keep_recent_tokens,
        )
        self.context.maintenance = ContextMaintenance(database, self.context, self.settings)
        self.tools = Tools(self.artifacts)
        self.reply_review = (
            SourceReplyReview(
                database,
                lambda: self.model,
                timeout=lambda: self.settings.timeout_for("main"),
                preemptible=lambda tid, active: (
                    self.loop.preemptible.add(tid) if active else self.loop.preemptible.discard(tid)
                ),
            )
            if review_replies
            else None
        )
        self.active = {}
        self.turn_tasks = {}
        self.wakeup = asyncio.Event()
        self.stopping = False
        self.supervisor = None
        self.external_monitor = None
        self.settled_route_recovery = None
        self.browser_monitor = None
        self.desktop_monitor = None
        self.control_monitor = None
        self.reminder_monitor = None
        self.proactive_monitor = None
        self.brief_monitor = None
        self.artifact_monitor = None
        self.native_reconciliation_monitor = None
        self.native_session_monitor = None
        self.swarm_recovery_monitor = None
        self.native_sessions = NativeSessions(database)
        self.native_reconciliation = NativeWorkspaceReconciliation(
            database, self.settings, resources=self.resources
        )
        self.session_dispatches = SessionDispatches(
            database, self.settings, artifacts=self.artifacts
        )
        targets = TargetDirectory(self.settings, self.session_dispatches)
        goal_schedule = GoalSchedule(
            database, ProjectGoalSchedule(self.settings, targets, self.files, self.tools)
        )
        coordination = SwarmCoordinationPolicy(database, targets)
        self.tools.admission = ProjectFileScope(database, targets, coordination).admit
        self.tools.turn_scope = coordination.tool_names
        self.tools.scoped_catalog = model_catalog
        self.tools.scoped_operation = coordination_operation
        self.tasks.revisions.project_workspace = targets.project_workspace
        if isinstance(self.executor, CodingExecutor):
            self.executor.project_workspace = targets.project_workspace
            self.executor.catalog = targets.executors
        register_main_tools(
            self.tools,
            self.tasks,
            self.memory,
            targets,
            TaskRouter(database, targets, self.settings, self.memory),
            reply_reviewer=self.reply_review,
            goal_continuation=GoalContinuation(
                database,
                lambda: self.reply_review,
                self.settings.memory_timezone,
                schedule=goal_schedule,
            ),
        )
        register_reminder_tools(
            self.tools,
            self.reminders,
            self.settings.memory_timezone,
            self.notification_policy,
            self.briefs,
        )
        add_worker_tools(
            self.tools, self.settings, self.artifacts, builtin_skills=authoring_skill()
        )
        register_file_tools(
            self.tools, self.files, images=WorkspaceImageReads(self.files, self.artifacts)
        )
        register_artifact_tools(self.tools, self.artifacts)
        mcp_socket = node_socket(database.data_root)
        self.mcp = MCPConnections(
            self.tools,
            self.settings.mcp_servers,
            self.artifacts,
            broker=MCPBroker(Path(mcp_socket), data_root=database.data_root)
            if mcp_socket
            else None,
        )
        self.browser = BrowserDriver(database, self.settings, self.resources, self.artifacts)
        if self.browser.config.get("enabled"):
            register_browser_tools(self.tools, self.browser)
        self.desktop = DesktopDriver(database, self.settings, self.resources, self.artifacts)
        if self.desktop.config["enabled"]:
            register_computer_tools(self.tools, self.desktop)

        self.swarms = SwarmPlans(
            database,
            self.tasks,
            self.conversations,
            self.wakeup,
            settings=self.settings,
            open_leader=swarm_leader(self.conversations),
            memory_backend=ProjectSwarmMemory(),
            check_reserved_provider=require_project_provider_available,
            coordinator_sessions=project_main_session_ids,
            scope_roster=partial(confirmed_swarm_roster, self.settings),
        )
        register_swarm_tools(
            self.tools,
            self.swarms,
            confirm=lambda *args, **kwargs: self.dispatch.confirm(*args, **kwargs),
            artifacts=self.artifacts,
            register_extensions=register_swarm_project_tools,
        )
        register_project_okr_tools(self.tools, database, self.settings)
        register_swarm_goal_tools(self.tools, database, self.wakeup, schedule=goal_schedule)
        register_publication_tools(
            self.tools,
            database,
            self.artifacts,
            lambda: self.reply_review,
            native_review_input=lambda binding: self.main_capabilities.capability_input(binding),
            native_artifact_view=lambda binding, artifact: self.main_capabilities.artifact_view(
                binding, artifact
            ),
        )
        register_research_tools(self.tools, self.tasks)
        register_foundations(self.tools, self.settings, command_paths=PROJECT_COMMAND_PATHS)

        def main_context():
            configuration = request_context(
                self.settings,
                workflow_instructions(
                    self.settings.main_instructions, self.tools.optional_skill_metadata()
                ),
                self.tools.catalog("main"),
            )
            if self.settings.context_maintenance_enabled:
                configuration.update(
                    contextMaintenance=True,
                    recentHours=self.settings.context_recent_hours,
                    recentTurns=self.settings.context_recent_turns,
                )
            return configuration

        self.context.request_context = main_context

        self.mailbox = TurnMailbox(database, hold_turn=pending_model_selection)
        self.journal = TurnJournal(database, render_delivery=render_completion_delivery)
        self.gateway = ToolGateway(database, self.tools, self.wakeup)
        self.cli_commands = CLICommands(database, self.tools, self.journal)
        self.manifests = PromptManifests(database)
        self.traces = ExecutionTraces(database)
        self.improvement = ImprovementStatus(database.data_root) if development_rsi else None
        self.debug = ExecutionDebug(database, self.context, self.settings, self.traces)
        self.dispatch = TaskDispatcher(
            database,
            self.tasks,
            executor,
            verifier,
            NativeExecutor(
                lambda *args, **kwargs: self.run_turn(*args, **kwargs),
                database,
                self.settings,
                resources=self.resources
                if self.browser.config.get("enabled") or self.desktop.config["enabled"]
                else None,
                artifacts=self.artifacts,
                project_workspace=targets.project_workspace,
            ),
            self.wakeup,
            self.active,
        )
        self.task_sessions = TaskSessions(database, self.executor)
        self.loop = AgentLoop(
            model,
            self.worker_model,
            self.settings,
            PromptBuilder(
                database,
                self.context,
                self.settings,
                memory=self.memory,
                skills=self.tools.optional_skill_metadata,
                workflow_reads=self.tools.loaded_workflow_metadata,
                execution_deadline=execution_deadline,
                swarms=self.swarms,
                coordination_guidance=daily_guidance,
                chat_images=ChatImages(database, self.artifacts, self.settings),
                vision=VisionInputs(database, self.artifacts, self.settings)
                if self.settings.route("worker").capabilities.get("images") is True
                else None,
            ),
            self.journal,
            self.tools,
            self.manifests,
            self.dispatch.charge_budget,
            self.turn_tasks,
            time.monotonic,
            self.gateway,
            reply_reviewer=self.reply_review,
            require_final_tool=require_final_tool,
        )
        self.scheduler = Scheduler(
            database,
            self.settings,
            self.context,
            self.dispatch,
            self.mailbox,
            self.run_turn,
            self.wakeup,
            self.active,
            self.memory_jobs,
            task_sessions=self.task_sessions,
            swarms=self.swarms,
            native_turn_binding=native_turn_binding,
            running_native_turns=running_native_mains,
        )
        self.chat = ConversationService(
            database,
            self.conversations,
            self.context,
            self.tasks,
            model,
            self.wakeup,
            self.turn_tasks,
            self.loop.preempt,
            model_binding=conversation_model_binding,
        )
        self.swarms.chat = self.chat
        self.model_settings = ModelSettings(self, configured_provider)
        self.chat.model_settings = self.model_settings
        if self.improvement is not None:
            self.improvement.ledger.shared_daily_limit = True
            self.improvement.provider_factory = self.improvement_provider
            self.improvement.research.provider_factory = self.improvement_provider
        self.capability_imports = CapabilityImports(self)
        self.capability_settings = CapabilitySettings(self)
        self.capability_markets = CapabilityMarkets(self)
        register_market_commands(self.tools, self.capability_markets)
        self.professional_capabilities = ProfessionalCapabilities(self)
        self.main_capabilities = NativeMainCapabilities(self)
        self.execution_capabilities = {"project_main": self.main_capabilities}
        self.main_executions = MainExecutions(
            self.db, self.settings, self.executor, capabilities=self.main_capabilities
        )
        self.main_model_selections = MainModelSelections(self.main_executions, self.wakeup)
        self.scheduler.control_jobs[JOB_KIND] = self.main_model_selections.advance
        self.member_model_selections = MemberModelSelections(database, self.executor, self.wakeup)
        self.scheduler.control_jobs[MEMBER_MODEL_JOB] = self.member_model_selections.advance
        if isinstance(self.executor, CodingExecutor):
            self.executor.capabilities = self.professional_capabilities

    def improvement_provider(self, settings, role):
        actual = "main" if role in {"main", "artifact_a"} else "worker"
        return configured_provider(settings, actual)

    async def run_turn(self, turn, *args, **kwargs):
        try:
            return await self._run_turn(turn, *args, **kwargs)
        finally:
            try:
                self.main_capabilities.artifact_views.release(turn["id"], turn.get("lease_epoch"))
            except OSError:
                log.exception("Native artifact view cleanup failed")

    async def _run_turn(self, turn, *args, **kwargs):
        loop = await self.main_executions.loop_for(self.loop, turn)
        if loop is not self.loop and turn.get("trigger_kind") == "continuation":
            turn = {**turn, "native_project_main": True}
        if self.improvement is None or not self.improvement.ledger.path.exists():
            return await loop.run(turn, *args, **kwargs)

        def scope(db):
            root = origin_turn(db, turn["owner_id"], turn_id=turn["id"])
            return dict(
                db.execute(
                    "SELECT id,created_ms FROM conversations WHERE id=? AND owner_id=?",
                    (root["conversation_id"], turn["owner_id"]),
                ).fetchone()
            )

        conversation = await self.db.call(scope)
        baseline = {key: getattr(self.settings.current, key) for key in BOUNDS}
        binding = await asyncio.to_thread(
            self.improvement.releases.bind,
            turn["owner_id"],
            conversation["id"],
            conversation["created_ms"],
            baseline,
        )
        token = policy_binding.set(binding)
        try:
            return await loop.run(turn, *args, **kwargs)
        finally:
            policy_binding.reset(token)

    async def start(self):
        self.mcp.start()
        await self.mcp.refresh()
        await self.professional_capabilities.recover()
        try:
            self.main_capabilities.artifact_views.recover()
        except (DomainError, OSError):
            log.exception("Native artifact view recovery failed")
        await self.model_settings.refresh_capacity()
        await self.scheduler.recover_leases()
        await self.conversations.recover()
        await self.memory_jobs.recover()
        await self.context.maintenance.recover()
        await self.resources.recover()
        await self.dispatch.recover()
        await self.swarms.recover()
        await self.briefs.recover()
        await self.native_sessions.recover()
        if self.settings.proactive_enabled:
            await self.proactive.recover()
        self.supervisor = asyncio.create_task(self.scheduler.run(), name="roami-agent-supervisor")
        if self.executor and getattr(self.executor, "can_reconcile", False):
            self.external_monitor = asyncio.create_task(self._monitor_external())
            self.settled_route_recovery = asyncio.create_task(
                self.main_executions.recover_settled_route_waits()
            )
        self.swarm_recovery_monitor = asyncio.create_task(self._monitor_swarm_recovery())
        self.browser_monitor = asyncio.create_task(self._monitor_browser())
        self.desktop_monitor = asyncio.create_task(self._monitor_desktop())
        self.control_monitor = asyncio.create_task(self._monitor_controls())
        self.reminder_monitor = asyncio.create_task(self._monitor_reminders())
        self.brief_monitor = asyncio.create_task(self._monitor_briefs())
        self.artifact_monitor = asyncio.create_task(self._monitor_artifacts())
        self.native_session_monitor = asyncio.create_task(self._monitor_native_sessions())
        if self.db.managed:
            self.native_reconciliation_monitor = asyncio.create_task(
                self._monitor_native_reconciliation()
            )
        if self.settings.proactive_enabled:
            self.proactive_monitor = asyncio.create_task(self._monitor_proactive())
        self.wakeup.set()
        if self.db.managed and self.improvement is not None:
            from roami_rsi.workflows.worker import EvaluationWorker

            self.improvement.worker = EvaluationWorker(
                self, self.improvement, runtime_factory=Runtime
            )
            await self.improvement.worker.start()
            from roami_rsi.workflows.research_worker import ResearchWorker

            self.improvement.research_worker = ResearchWorker(self, self.improvement)
            await self.improvement.research_worker.start()
            from roami_rsi.workflows.pipeline_reports import PipelineReportWorker

            self.improvement.report_worker = PipelineReportWorker(
                self.improvement, settings=lambda: self.settings.current
            )
            await self.improvement.report_worker.start()

    async def _monitor(self, label, interval, tick, *, initial_delay=False):
        delay = interval if initial_delay else 0
        failures = 0
        while not self.stopping:
            if delay:
                await asyncio.sleep(delay)
            if self.stopping:
                return
            try:
                await tick()
            except Exception:  # noqa: BLE001 — background supervision boundary
                failures = failure_delay(log, label, failures, interval)
                delay = failures
            else:
                failures = 0
                delay = interval

    async def _monitor_native_sessions(self):
        await self._monitor("Native session projection", 5, self.native_sessions.maintain)

    async def _monitor_native_reconciliation(self):
        await self._monitor(
            "Native workspace stop reconciliation", 2, self.native_reconciliation.tick
        )

    async def _monitor_artifacts(self):
        async def tick():
            summary = await self.artifact_retention.collect()
            if summary["errors"]:
                log.warning("Artifact retention skipped unsafe or unavailable files")

        await self._monitor(
            "Artifact retention", self.artifact_retention.interval_seconds, tick, initial_delay=True
        )

    async def _monitor_reminders(self):
        await self._monitor("Reminder scheduling", 1, self.reminders.tick)

    async def _monitor_proactive(self):
        async def tick():
            if not self.reconfiguring:
                await self.proactive.tick()

        await self._monitor("Proactive evaluation", 1, tick)

    async def _monitor_briefs(self):
        async def tick():
            if not self.reconfiguring:
                await self.briefs.tick()

        await self._monitor("Daily brief scheduling", 1, tick)

    async def _monitor_browser(self):
        await self._monitor("Browser operation observation", 1, self.browser.reconcile)

    async def _monitor_desktop(self):
        await self._monitor("Desktop operation observation", 1, self.desktop.reconcile)

    async def _monitor_controls(self):
        await self._monitor("Resource takeover observation", 0.2, self.controls.release_ready)

    async def _monitor_swarm_recovery(self):
        from roami_agent.dispatch.swarm_work_control import advance_pauses
        from roami_agent.storage.swarm_recovery_watchdog import scan

        def reconcile(db):
            advance_pauses(db)
            return scan(db)

        async def tick():
            queued, alerts = await self.db.call(reconcile, write=True)
            if queued:
                self.wakeup.set()
            for alert in alerts:
                log.warning("Team recovery SLA exceeded: %s", alert)

        await self._monitor("Team recovery watchdog", 30, tick)

    async def _monitor_external(self):
        async def tick():
            expired = await self.executor.poll(self.tasks)
            for task, run in expired or ():
                await self.dispatch.complete(
                    task,
                    run,
                    {
                        "state": "failed",
                        "summary": "EXECUTION_DEADLINE_STOP_UNCONFIRMED",
                        "outcomeKnown": False,
                        "retryable": False,
                    },
                    "interrupted",
                    unknown=True,
                )
            self.wakeup.set()

        await self._monitor("External executor observation", 1, tick)

    async def close(self):
        self.stopping = True
        self.scheduler.stopping = self.dispatch.stopping = True
        self.mcp.shutting_down = True
        if self.improvement is not None and self.improvement.report_worker:
            await self.improvement.report_worker.close()
        if self.improvement is not None and self.improvement.research_worker:
            await self.improvement.research_worker.close()
        if self.improvement is not None and self.improvement.worker:
            await self.improvement.worker.close()
        if self.supervisor:
            self.supervisor.cancel()
            await asyncio.gather(self.supervisor, return_exceptions=True)
        if self.external_monitor:
            self.external_monitor.cancel()
            await asyncio.gather(self.external_monitor, return_exceptions=True)
        if self.settled_route_recovery:
            self.settled_route_recovery.cancel()
            await asyncio.gather(self.settled_route_recovery, return_exceptions=True)
        if self.reminder_monitor:
            self.reminder_monitor.cancel()
            await asyncio.gather(self.reminder_monitor, return_exceptions=True)
        if self.proactive_monitor:
            self.proactive_monitor.cancel()
            await asyncio.gather(self.proactive_monitor, return_exceptions=True)
        if self.brief_monitor:
            self.brief_monitor.cancel()
            await asyncio.gather(self.brief_monitor, return_exceptions=True)
        if self.browser_monitor:
            self.browser_monitor.cancel()
            await asyncio.gather(self.browser_monitor, return_exceptions=True)
        if self.desktop_monitor:
            self.desktop_monitor.cancel()
            await asyncio.gather(self.desktop_monitor, return_exceptions=True)
        if self.native_reconciliation_monitor:
            self.native_reconciliation_monitor.cancel()
            await asyncio.gather(self.native_reconciliation_monitor, return_exceptions=True)
        if self.artifact_monitor:
            self.artifact_monitor.cancel()
            await asyncio.gather(self.artifact_monitor, return_exceptions=True)
        if self.control_monitor:
            self.control_monitor.cancel()
            await asyncio.gather(self.control_monitor, return_exceptions=True)
        if self.swarm_recovery_monitor:
            self.swarm_recovery_monitor.cancel()
            await asyncio.gather(self.swarm_recovery_monitor, return_exceptions=True)
        if self.native_session_monitor:
            self.native_session_monitor.cancel()
            await asyncio.gather(self.native_session_monitor, return_exceptions=True)
        running = [item["handle"] for item in self.active.values()]
        for handle in running:
            handle.cancel()
        await asyncio.gather(*running, return_exceptions=True)
        await self.native_sessions.flush()
        await self.main_capabilities.close()
        try:
            self.main_capabilities.artifact_views.close()
        except OSError:
            log.exception("Native artifact view cleanup failed")
        await self.professional_capabilities.close()
        await self.capability_markets.close()
        await self.mcp.close()
        await self.desktop.close()
        await self.files.close()
        await self.artifact_retention.close()
        await self.artifacts.close()
        await self.model_settings.close()


def create_app(runtime: Runtime, *, manage_lifecycle=True):
    runtime.db.message_content = OKR_MESSAGE_CONTENT
    service = runtime.improvement

    app = create_agent_app(
        runtime,
        manage_lifecycle=manage_lifecycle,
        mount_conversation_intake=mount_project_conversations,
        status_capabilities={**PROJECT_STATUS_CAPABILITIES, "developmentRsi": service is not None},
    )
    if service is not None:
        mount_rsi_routes(app, service, current_settings=lambda: runtime.settings.current)
    return app


def evaluation_cli():
    from roami_rsi.entrypoints.cli import main

    main(runtime_factory=Runtime)


def evaluation_container():
    from roami_rsi.evaluation.execution.container_agent import run

    run(runtime_factory=Runtime)


async def run_conversation_scenario(
    scenario, root, *, settings=None, provider=None, review_replies=False
):
    from roami_rsi.evaluation.conversation_scenarios import run_conversation

    return await run_conversation(
        scenario,
        root,
        runtime_factory=Runtime,
        settings=settings,
        provider=provider,
        review_replies=review_replies,
    )


async def serve(args):
    settings = load_model_settings(Settings.load(args.config), args.data_root)
    validate_servers(settings.mcp_servers)
    database = Database(args.database, args.data_root)
    await database.open()
    if args.initialize:
        await database.close()
        return

    provider = configured_provider(settings, "main")
    worker = configured_provider(settings, "worker")
    runtime = Runtime(
        database,
        provider,
        settings=settings,
        worker_model=worker,
        executor=CodingExecutor(database, settings),
        development_rsi=getattr(args, "development_rsi", False),
        review_replies=True,
        require_final_tool=True,
    )
    runtime.managed_parent = getattr(args, "parent_fd", None) is not None
    try:
        args.socket.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
        os.chmod(args.socket.parent, 0o700)
        os.umask(0o077)
        if args.socket.exists():
            metadata = args.socket.lstat()
            if not stat.S_ISSOCK(metadata.st_mode) or metadata.st_uid != os.geteuid():
                raise RuntimeError("AGENT_SOCKET_PATH_CONFLICT")
            with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as probe:
                try:
                    probe.connect(str(args.socket))
                except ConnectionRefusedError:
                    args.socket.unlink()
                else:
                    raise RuntimeError("AGENT_SOCKET_ALREADY_LISTENING")
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as bound:
            bound.bind(str(args.socket))
            os.chmod(args.socket, 0o600)
            bound.listen(128)
            bound.setblocking(False)
            server = uvicorn.Server(
                uvicorn.Config(
                    create_app(runtime),
                    uds=str(args.socket),
                    log_level="info",
                    timeout_graceful_shutdown=3,
                )
            )
            parent_fd = getattr(args, "parent_fd", None)
            loop = asyncio.get_running_loop()
            if parent_fd is not None:

                def parent_closed():
                    if not os.read(parent_fd, 1):
                        server.should_exit = True
                        loop.remove_reader(parent_fd)

                loop.add_reader(parent_fd, parent_closed)
            try:
                await server.serve(sockets=[bound])
            finally:
                if parent_fd is not None:
                    loop.remove_reader(parent_fd)
                    os.close(parent_fd)
    finally:
        await runtime.close()
        await provider.close()
        if worker is not provider:
            await worker.close()
        await database.close()


def main():
    parser = argparse.ArgumentParser(
        description="Roami Agent private service; start via roami agent serve"
    )
    parser.add_argument("--data-root", type=Path, required=True)
    parser.add_argument("--database", type=Path, required=True)
    parser.add_argument("--config", type=Path, required=True)
    parser.add_argument("--socket", type=Path)
    parser.add_argument("--initialize", action="store_true")
    parser.add_argument("--development-rsi", action="store_true", help=argparse.SUPPRESS)
    parser.add_argument("--parent-fd", type=int)
    args = parser.parse_args()
    if not args.initialize and not args.socket:
        parser.error("--socket is required when serving")
    asyncio.run(serve(args))


if __name__ == "__main__":
    main()
