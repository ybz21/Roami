"""Declare the project integration through the public runtime extension contracts."""

from roami_agent.app import Runtime as AgentRuntime
from roami_agent.app import create_app
from roami_agent.spi import RuntimePlugin
from roami_okr.authoring_skill import authoring_skill
from roami_okr.coordination import daily_guidance
from roami_okr.coordination_policy import ProjectToolAdmission
from roami_okr.daily_routes import schedule_context
from roami_okr.date_trigger import check_trigger
from roami_okr.goal_schedule import ProjectGoalSchedule
from roami_okr.http import PROJECT_STATUS_CAPABILITIES, mount_project_conversations
from roami_okr.message_content import OKR_MESSAGE_CONTENT
from roami_okr.project import ProjectScope
from roami_okr.readiness import JOB_KIND, ProjectReadiness, queue_verification
from roami_okr.swarm_memory import ProjectSwarmMemory
from roami_okr.swarm_tools import register_swarm_project_tools
from roami_okr.tools import register_project_okr_tools
from roami_publication.catalog import register_publication_tools
from roami_publication.main_media_images import main_media_images
from roami_publication.review_input_recovery import review_input_recovery

__all__ = ["Runtime", "create_app"]


def register_tools(runtime):
    register_publication_tools(
        runtime.tools,
        runtime.db,
        runtime.artifacts,
        lambda: runtime.reply_review,
        native_review_input=runtime.main_capabilities.capability_input,
        native_artifact_view=runtime.main_capabilities.artifact_view,
    )
    register_project_okr_tools(runtime.tools, runtime.db, runtime.settings)


def Runtime(database, model, **options):
    readiness = None

    def controls(runtime):
        nonlocal readiness
        readiness = ProjectReadiness(runtime, runtime.goal_continuation.schedule.source)
        return {JOB_KIND: readiness.advance}

    def mount(app, runtime):
        mount_project_conversations(app, runtime, readiness)

    return AgentRuntime(
        database,
        model,
        plugin=RuntimePlugin(
            message_context=OKR_MESSAGE_CONTENT,
            scope_provider=ProjectScope,
            tools=ProjectToolAdmission(),
            builtin_skills=authoring_skill(),
            register_swarm_tools=register_swarm_project_tools,
            register_tools=register_tools,
            memory_backend=ProjectSwarmMemory(),
            schedule_source=ProjectGoalSchedule,
            check_schedule_trigger=check_trigger,
            schedule_context=schedule_context,
            on_schedule=queue_verification,
            coordination_guidance=daily_guidance,
            turn_images=main_media_images,
            error_recovery=review_input_recovery,
            control_jobs=controls,
            mount_intake=mount,
            status_capabilities=PROJECT_STATUS_CAPABILITIES,
        ),
        **options,
    )
