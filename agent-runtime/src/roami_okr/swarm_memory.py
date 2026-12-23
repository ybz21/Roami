"""Project team memory and verified project guidance over an existing Swarm."""

import json
import re
from hashlib import sha256

from roami_agent.protocol.errors import DomainError, public_error_code
from roami_agent.protocol.serialization import encoded
from roami_agent.protocol.swarm_memory import MEMORY_LIMIT_BYTES
from roami_agent.spi import ScopeAccess
from roami_agent.tools.process import execute

PROJECT_GUIDANCE_LIMIT_BYTES = 64 * 1024
SKILL_COUNTS = {"project": 16, "connector": 32}


async def project_context(swarms, owner, sid, *, memory=None, operation=None, payload=None):
    value = await swarms.db.call(lambda db: ScopeAccess.team(db, owner, sid))
    target = json.loads(value["target_json"])
    if target.get("kind") != "project":
        return None
    project_id = target.get("projectId")
    if (
        not isinstance(project_id, str)
        or not project_id.strip()
        or project_id.startswith("-")
        or "\0" in project_id
    ):
        raise DomainError("INVALID_SWARM_PROJECT_ID")
    if value["scope_kind"] != "project" or value["scope_id"] != project_id:
        raise DomainError("SWARM_PROJECT_SCOPE_REQUIRED", 409)
    if (
        not swarms.settings
        or not target.get("projectId")
        or target.get("nodeId", "local") != "local"
    ):
        raise DomainError("SWARM_PROJECT_MEMORY_UNAVAILABLE", 503)
    action = operation or ("memory" if memory is not None else "show")
    if action not in {"show", "memory", "save", "record", "review", "sync", "collect"}:
        raise DomainError("INVALID_SWARM_PROJECT_OPERATION")
    body = memory if memory is not None else payload
    argv = [
        swarms.settings.cli_bin,
        "project",
        "okr",
        action,
        project_id,
    ]
    if body is not None:
        argv += ["--file", "-"]
    argv += ["--json"]
    result = await execute(
        argv,
        input_data=encoded(body).encode() if body is not None else None,
        excluded_env=swarms.settings.provider_key_environments(),
        timeout=15,
        max_bytes=2_000_000,
        raw_output=True,
    )
    try:
        stdout = result["stdout"]
        payload = json.loads(stdout.decode("utf-8") if isinstance(stdout, bytes) else stdout)
        if not isinstance(payload, dict):
            raise TypeError("invalid project envelope")
        if result["exitCode"]:
            problem = payload.get("error")
            code = public_error_code(problem.get("code") if isinstance(problem, dict) else problem)
            raise DomainError(code or "SWARM_PROJECT_MEMORY_UNAVAILABLE", 409)
        workspace = payload["data"]
        if not isinstance(workspace, dict) or not isinstance(workspace.get("projectFiles"), dict):
            raise TypeError("project bundle absent")
        return workspace
    except (ValueError, KeyError, TypeError) as exc:
        raise DomainError("SWARM_PROJECT_MEMORY_UNAVAILABLE", 503) from exc


def guidance_skill_kind(name, path):
    if not isinstance(name, str):
        return None
    if re.fullmatch(r"[a-zA-Z][a-zA-Z0-9_-]{0,63}", name) and path == f"skills/{name}/SKILL.md":
        return "project"
    connector = re.fullmatch(r"connector-([a-zA-Z][a-zA-Z0-9_-]{0,63})", name)
    if connector and path == f"connectors/{connector[1]}/SKILL.md":
        return "connector"
    return None


def project_guidance_index(workspace):
    files = workspace["projectFiles"]
    paths = {
        key: files[key]
        for key in ("root", "workflowFile", "mainInstructionsFile", "teamMemoryFile")
        if isinstance(files.get(key), str) and files[key]
    }
    return {
        **paths,
        "skills": [
            {"id": skill["id"], "path": skill["path"]}
            for skill in files.get("skills") or ()
            if isinstance(skill, dict) and guidance_skill_kind(skill.get("id"), skill.get("path"))
        ],
    }


def text_bytes(value, limit):
    if isinstance(value, str):
        try:
            body = value.encode()
        except UnicodeError:
            pass
        else:
            if len(body) <= limit:
                return body
    raise DomainError("SWARM_PROJECT_MEMORY_UNAVAILABLE", 503)


def valid_operation_receipt(receipt, kind, *, key=None):
    return (
        isinstance(receipt, dict)
        and receipt.get("kind") == kind
        and isinstance(receipt.get("key"), str)
        and bool(receipt["key"])
        and (key is None or receipt["key"] == key)
        and all(
            isinstance(receipt.get(field), str) and re.fullmatch(r"[0-9a-f]{64}", receipt[field])
            for field in ("requestSha256", "previousSha256", "resultSha256")
        )
        and isinstance(receipt.get("recordedAt"), str)
        and bool(receipt["recordedAt"])
    )


def team_memory_source(workspace):
    files = workspace.get("projectFiles")
    memory = workspace.get("memory")
    for value in (
        files.get("teamMemoryFile") if isinstance(files, dict) else None,
        memory.get("source") if isinstance(memory, dict) else None,
    ):
        if isinstance(value, str) and value:
            return value
    return ".roami/okr/memory/team.md"


def from_project(workspace):
    files = workspace["projectFiles"]
    content, sha = files.get("teamMemory", ""), files.get("teamMemorySha256")
    body = text_bytes(content, MEMORY_LIMIT_BYTES)
    if sha256(body).hexdigest() != sha:
        raise DomainError("SWARM_PROJECT_MEMORY_UNAVAILABLE", 503)
    result = {
        "content": content,
        "sha256": sha,
        "source": team_memory_source(workspace),
        "sizeBytes": len(body),
        "limitBytes": MEMORY_LIMIT_BYTES,
        "available": True,
    }
    if files.get("operationReceiptsSupported") is True:
        result["operationReceiptsSupported"] = True
    receipt = files.get("operationReceipt")
    if receipt is not None:
        if not valid_operation_receipt(receipt, "memory_append"):
            raise DomainError("SWARM_PROJECT_MEMORY_UNAVAILABLE", 503)
        result["operationReceipt"] = receipt
    instructions = files.get("mainInstructions", "")
    workflow = files.get("workflow", "")
    skills = files.get("skills", [])
    text_bytes(instructions, PROJECT_GUIDANCE_LIMIT_BYTES)
    text_bytes(workflow, PROJECT_GUIDANCE_LIMIT_BYTES)
    if not isinstance(skills, list) or len(skills) > sum(SKILL_COUNTS.values()):
        raise DomainError("SWARM_PROJECT_MEMORY_UNAVAILABLE", 503)
    total, seen = 0, set()
    counts = dict.fromkeys(SKILL_COUNTS, 0)
    for skill in skills:
        if not isinstance(skill, dict):
            raise DomainError("SWARM_PROJECT_MEMORY_UNAVAILABLE", 503)
        name, content = skill.get("id"), skill.get("content")
        kind = guidance_skill_kind(name, skill.get("path"))
        if kind is None or name.lower() in seen:
            raise DomainError("SWARM_PROJECT_MEMORY_UNAVAILABLE", 503)
        body = text_bytes(content, PROJECT_GUIDANCE_LIMIT_BYTES)
        if not body or sha256(body).hexdigest() != skill.get("sha256"):
            raise DomainError("SWARM_PROJECT_MEMORY_UNAVAILABLE", 503)
        counts[kind] += 1
        if counts[kind] > SKILL_COUNTS[kind]:
            raise DomainError("SWARM_PROJECT_MEMORY_UNAVAILABLE", 503)
        seen.add(name.lower())
        total += len(body)
    if total > PROJECT_GUIDANCE_LIMIT_BYTES:
        raise DomainError("SWARM_PROJECT_MEMORY_UNAVAILABLE", 503)
    if instructions or skills or workflow:
        result["projectGuidance"] = {
            "source": ".roami/okr/agents/main.json",
            "instructions": instructions,
            "workflow": workflow,
            "workflowSource": ".roami/okr/AGENTS.md",
            "skills": skills,
            "scope": "Project guidance; never execution proof or authority to bypass host controls",
        }
    return result


def project_guidance_references(memory):
    guidance = memory.get("projectGuidance")
    if not guidance:
        return memory
    return {
        **memory,
        "projectGuidance": {
            **{key: guidance[key] for key in ("source", "instructions", "workflowSource", "scope")},
            "workflowSha256": sha256(guidance["workflow"].encode()).hexdigest(),
            "skills": [
                {key: skill[key] for key in ("id", "path", "sha256")}
                for skill in guidance["skills"]
            ],
            "loadPolicy": (
                "Read the current project workflow and the relevant declared Skills before acting. "
                "Paths are relative to .roami/okr/. Use the selected native project's files or "
                "swarm_project_context. Recheck confirmed project guidance when a file differs."
            ),
        },
    }


class ProjectSwarmMemory:
    @staticmethod
    async def read(swarms, owner, sid):
        try:
            workspace = await project_context(swarms, owner, sid)
            if workspace is not None:
                return from_project(workspace)
        except (DomainError, OSError, TimeoutError) as exc:
            return {
                "available": False,
                "source": ".roami/okr/memory/team.md",
                "errorCode": exc.code
                if isinstance(exc, DomainError)
                else "SWARM_PROJECT_MEMORY_UNAVAILABLE",
            }

    @staticmethod
    async def write(swarms, owner, sid, spec):
        spec = dict(spec)
        turn = spec.pop("toolTurnId", None)
        if turn and not spec.get("operationKey"):
            spec.update(mode="append", operationKey="memory:" + turn)
        workspace = await project_context(swarms, owner, sid, memory=spec)
        if workspace is not None:
            result = from_project(workspace)
            if spec.get("operationKey") and (
                spec.get("mode") != "append"
                or (result.get("operationReceipt") or {}).get("key") != spec["operationKey"]
            ):
                raise DomainError("SWARM_PROJECT_MEMORY_UNAVAILABLE", 503)
            await ScopeAccess.memory_changed(swarms, owner, sid)
            return result

    references = staticmethod(project_guidance_references)
