"""Assemble the project integration on top of the standalone Agent runtime."""

import asyncio
import logging
from functools import partial

from roami_agent.app import Runtime as AgentRuntime
from roami_agent.app import create_app as create_agent_app
from roami_agent.dispatch.swarm_goal_schedule import GoalSchedule
from roami_agent.executors.roami_cli import CodingExecutor
from roami_agent.protocol.errors import DomainError
from roami_agent.tools.swarm_goal_catalog import register_schedule_wait
from roami_okr.authoring_skill import authoring_skill
from roami_okr.command_paths import PROJECT_COMMAND_PATHS
from roami_okr.coordination import daily_guidance
from roami_okr.coordination_catalog import model_catalog
from roami_okr.coordination_catalog import operation as coordination_operation
from roami_okr.coordination_policy import SwarmCoordinationPolicy
from roami_okr.file_scope import ProjectFileScope
from roami_okr.goal_schedule import ProjectGoalSchedule
from roami_okr.http import PROJECT_STATUS_CAPABILITIES, mount_project_conversations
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
from roami_okr.readiness import JOB_KIND as PROJECT_READINESS_JOB
from roami_okr.readiness import ProjectReadiness
from roami_okr.swarm_memory import ProjectSwarmMemory
from roami_okr.swarm_tools import register_swarm_project_tools
from roami_okr.tools import register_project_okr_tools
from roami_publication.catalog import register_publication_tools

__all__ = ["Runtime", "create_app"]

log = logging.getLogger(__name__)


def create_app(runtime, *, manage_lifecycle=True, socket_auth=None):
    return create_agent_app(
        runtime,
        manage_lifecycle=manage_lifecycle,
        mount_conversation_intake=mount_project_conversations,
        status_capabilities=PROJECT_STATUS_CAPABILITIES,
        socket_auth=socket_auth,
    )


class Runtime(AgentRuntime):
    def __init__(self, database, model, **options):
        super().__init__(
            database,
            model,
            builtin_skills=authoring_skill(),
            register_swarm_extensions=register_swarm_project_tools,
            **options,
        )
        self.db.message_content = OKR_MESSAGE_CONTENT
        self.swarms.open_leader = swarm_leader(self.conversations)
        self.swarms.memory_backend = ProjectSwarmMemory()
        self.swarms.check_reserved_provider = require_project_provider_available
        self.swarms.coordinator_sessions = project_main_session_ids
        self.swarms.scope_roster = partial(confirmed_swarm_roster, self.settings)
        if isinstance(self.executor, CodingExecutor):
            self.executor.check_reserved_provider = require_project_provider_available
        project_schedule = ProjectGoalSchedule(self.settings, self.targets, self.files, self.tools)
        goal_schedule = GoalSchedule(database, project_schedule)
        self.project_readiness = ProjectReadiness(self, project_schedule)
        self.scheduler.control_jobs[PROJECT_READINESS_JOB] = self.project_readiness.advance
        self.goal_continuation.schedule = goal_schedule
        register_schedule_wait(self.tools, goal_schedule)
        coordination = SwarmCoordinationPolicy(database, self.targets)
        self.tools.admission = ProjectFileScope(database, self.targets, coordination).admit
        self.tools.turn_scope = coordination.tool_names
        self.tools.scoped_catalog = model_catalog
        self.tools.scoped_operation = coordination_operation
        self.tools.directory.command_paths.update(PROJECT_COMMAND_PATHS)
        self.mailbox.hold_turn = pending_model_selection
        self.loop.context.coordination_guidance = daily_guidance
        self.scheduler.native_turn_binding = native_turn_binding
        self.scheduler.running_native_turns = running_native_mains
        self.chat.model_binding = conversation_model_binding
        self.settled_route_recovery = None
        self.main_capabilities = NativeMainCapabilities(self)
        self.execution_capabilities["project_main"] = self.main_capabilities
        self.main_executions = MainExecutions(
            self.db, self.settings, self.executor, capabilities=self.main_capabilities
        )
        self.main_model_selections = MainModelSelections(self.main_executions, self.wakeup)
        self.scheduler.control_jobs[JOB_KIND] = self.main_model_selections.advance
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
        register_project_okr_tools(self.tools, database, self.settings)

    async def run_turn(self, turn, *args, **kwargs):
        try:
            loop = await self.main_executions.loop_for(self.loop, turn)
            if loop is not self.loop and turn.get("trigger_kind") == "continuation":
                turn = {**turn, "native_project_main": True}
            return await self.run_loop(loop, turn, *args, **kwargs)
        finally:
            try:
                self.main_capabilities.artifact_views.release(turn["id"], turn.get("lease_epoch"))
            except OSError:
                log.exception("Native artifact view cleanup failed")

    async def start(self):
        try:
            self.main_capabilities.artifact_views.recover()
        except (DomainError, OSError):
            log.exception("Native artifact view recovery failed")
        await super().start()
        if self.external_monitor:
            self.settled_route_recovery = asyncio.create_task(
                self.main_executions.recover_settled_route_waits()
            )

    async def close(self):
        if self.settled_route_recovery:
            self.settled_route_recovery.cancel()
        try:
            await super().close()
        finally:
            if self.settled_route_recovery:
                await asyncio.gather(self.settled_route_recovery, return_exceptions=True)
