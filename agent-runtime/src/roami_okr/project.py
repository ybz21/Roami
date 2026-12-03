"""Registered project operations for independent, project-bound goal conversations."""

import json

from roami_agent.protocol.errors import DomainError, public_error_code
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.okr_facade import owned, row
from roami_agent.tools.process import execute

PROJECT_CONTEXT_VIEW = {"type": "string", "enum": ["full", "revision"]}
PROJECT_UPDATE_OPERATIONS = ("save", "collect", "record", "sync")


def workspace_revision(workspace, project):
    revision = workspace.get("revision")
    if workspace.get("projectId", project) != project or type(revision) is not int or revision < 0:
        raise DomainError("PROJECT_OKR_UNAVAILABLE", 503)
    return {"projectId": project, "revision": revision}


def project_id(value):
    if not isinstance(value, str) or not value.strip() or value.startswith("-") or "\0" in value:
        raise DomainError("INVALID_OKR_PROJECT_ID")
    return value


async def request(settings, argv, body=None):
    result = await execute(
        [settings.cli_bin, *argv, *(["--file", "-"] if body is not None else []), "--json"],
        input_data=encoded(body).encode() if body is not None else None,
        excluded_env=settings.provider_key_environments(),
        timeout=15,
        max_bytes=2_000_000,
    )
    try:
        value = json.loads(result["stdout"])
        if result["exitCode"]:
            problem = value.get("error")
            code = public_error_code(problem.get("code") if isinstance(problem, dict) else problem)
            raise DomainError(code or "PROJECT_OKR_UNAVAILABLE", 409)
        return value["data"]
    except (ValueError, KeyError, TypeError, AttributeError) as exc:
        raise DomainError("PROJECT_OKR_UNAVAILABLE", 503) from exc


async def registered_project(settings, value):
    pid = project_id(value)
    entry = await request(settings, ["project", "show", pid, "--identity"])
    if not isinstance(entry, dict) or entry.get("key") != pid:
        raise DomainError("PROJECT_OKR_UNAVAILABLE", 503)
    return pid


async def operation(settings, pid, action, payload=None):
    if action not in {"show", "save", "collect", "record", "review", "sync", "memory"}:
        raise DomainError("INVALID_OKR_OPERATION")
    value = await request(settings, ["project", "okr", action, project_id(pid)], payload)
    if value is not None and not isinstance(value, dict):
        raise DomainError("PROJECT_OKR_UNAVAILABLE", 503)
    return value


async def confirmed_swarm_roster(settings, pid):
    roster = await request(settings, ["project", "okr", "roster", project_id(pid)])
    if roster is None:
        return None
    if (
        not isinstance(roster, dict)
        or roster.get("projectId") != pid
        or not isinstance(roster.get("swarmId"), str)
        or not isinstance(roster.get("members"), dict)
        or any(
            not member_id or not isinstance(executor, str) or not executor
            for member_id, executor in roster["members"].items()
        )
    ):
        raise DomainError("PROJECT_OKR_UNAVAILABLE", 503)
    return roster


async def bound_project(database, binding, *, require_coordinator=False):
    if binding.get("taskId") or binding.get("executionRunId") or binding.get("role") == "worker":
        raise DomainError("PROJECT_OKR_MAIN_REQUIRED", 403)

    def read(db):
        owned(db, binding["owner"], binding["conversation"])
        value = row(
            db,
            "SELECT project_id FROM project_conversations WHERE conversation_id=? AND owner_id=?",
            (binding["conversation"], binding["owner"]),
        )
        if not value:
            raise DomainError("PROJECT_OKR_CONTEXT_REQUIRED", 403)
        if require_coordinator:
            canonical = row(
                db,
                "SELECT conversation_id FROM project_mains WHERE owner_id=? AND project_id=?",
                (binding["owner"], value["project_id"]),
            )
            if canonical is None or canonical["conversation_id"] != binding["conversation"]:
                raise DomainError("PROJECT_OKR_MAIN_CONFLICT", 403)
        expected = binding.get("coordinationProjectId")
        if expected is not None and value["project_id"] != expected:
            raise DomainError("SWARM_COORDINATION_SCOPE_CONFLICT", 403)
        return value["project_id"]

    return await database.call(read)
