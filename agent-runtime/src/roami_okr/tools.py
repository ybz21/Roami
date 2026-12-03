"""Project-scoped OKR tools for the goal's persistent coordinator."""

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.swarm_memory import MEMORY_LIMIT_BYTES
from roami_agent.protocol.tools import Tool, object_schema
from roami_okr.main import project_team
from roami_okr.project import (
    PROJECT_CONTEXT_VIEW,
    PROJECT_UPDATE_OPERATIONS,
    bound_project,
    operation,
    workspace_revision,
)


def register_project_okr_tools(registry, database, settings):
    from roami_okr.memory_edit import register_project_memory_edit

    register_project_memory_edit(registry, database, settings)
    from roami_okr.review import register_project_review

    register_project_review(registry, database, settings)

    async def context(args, binding):
        pid = await bound_project(database, binding)
        workspace = await operation(settings, pid, "show")
        if workspace is not None and args.get("view") == "revision":
            return {**workspace_revision(workspace, pid), "saved": True}
        return {**(workspace or {}), "projectId": pid, "saved": workspace is not None}

    async def update(args, binding):
        action, payload = args["operation"], args["payload"]
        if action not in PROJECT_UPDATE_OPERATIONS:
            raise DomainError("INVALID_OKR_OPERATION", 403)
        pid = await bound_project(database, binding, require_coordinator=action == "sync")
        if action == "save" and payload.get("swarm"):
            team = await database.call(
                lambda db: project_team(db, binding["owner"], pid, payload["swarm"])
            )
            if team["conversation_id"] != binding["conversation"]:
                raise DomainError("PROJECT_OKR_TEAM_CONFLICT", 409)
        if action == "sync":
            payload = {**payload, "conversationId": binding["conversation"]}
        return await operation(settings, pid, action, payload)

    async def append_memory(args, binding):
        pid = await bound_project(database, binding)
        turn = binding.get("turnId")
        if not isinstance(turn, str) or not turn or len(turn) > 100:
            raise DomainError("PROJECT_MEMORY_TURN_REQUIRED", 403)
        try:
            size = len(args["content"].encode())
        except UnicodeError:
            raise DomainError("INVALID_SWARM_MEMORY") from None
        if size > MEMORY_LIMIT_BYTES:
            raise DomainError("INVALID_SWARM_MEMORY")
        return await operation(
            settings,
            pid,
            "memory",
            {
                "mode": "append",
                "operationKey": "memory:" + turn,
                "content": args["content"],
                "expectedSha256": args["expectedSha256"],
            },
        )

    registry.add(
        Tool(
            "project_okr_memory_append",
            "Append verified lasting knowledge to this project's team memory, preserving existing text. Read project_okr_context first and use projectFiles.teamMemorySha256 as expectedSha256. Supply only the new knowledge as content. Conflicts require rereading; never probe live writes with placeholder/test content. The host retains prior bytes in memory/history for recovery.",
            object_schema(
                {
                    "content": {"type": "string", "minLength": 1, "maxLength": MEMORY_LIMIT_BYTES},
                    "expectedSha256": {"type": "string", "pattern": "^[0-9a-f]{64}$"},
                },
                ["content", "expectedSha256"],
            ),
            append_memory,
            effect="write",
            main=True,
        )
    )

    registry.add(
        Tool(
            "project_okr_context",
            "Read this goal conversation's bound registered project OKR: current revision, definitions, dashboard, dated observations/reviews and project instructions/memory. Use view=revision when only checking the current revision. For one confirmed Swarm Connector batch use swarm_connector_batch with includeObservations instead of retrieving this full workspace. A new goal returns saved=false without invented metrics. Project selection is fixed by the host and cannot be supplied by the model.",
            object_schema({"view": PROJECT_CONTEXT_VIEW}),
            context,
            effect="read",
            main=True,
        )
    )
    registry.add(
        Tool(
            "project_okr_update",
            "Apply a user-confirmed OKR change only to this goal conversation's bound project. First read project_okr_context; use its revision and the existing validated project operation JSON. Save objective, dashboard, Connector bindings and desired team roles (team.schemaVersion=1, roles with id/name/executor/duty); saving roles does not register or dispatch members. Collect registered sources, record real observations or sync staged definitions. Use project_okr_review for reviews and project_okr_memory_append or project_okr_memory_edit for team memory. Never discover schemas by probing live writes. For whole-project creation discover okr-development. Conflicts require rereading.",
            object_schema(
                {
                    "operation": {
                        "type": "string",
                        "enum": list(PROJECT_UPDATE_OPERATIONS),
                    },
                    "payload": {"type": "object"},
                },
                ["operation", "payload"],
            ),
            update,
            effect="write",
            main=True,
        )
    )
