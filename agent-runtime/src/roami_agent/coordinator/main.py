"""One durable coordinator identity per configured scope."""

import json

from roami_agent.protocol.errors import DomainError
from roami_agent.storage.database import row, rows
from roami_agent.storage.transcript_repository import owned


class ProjectMainUnbound(Exception):
    pass


def project_team(db, owner, project_id, swarm_id):
    if not isinstance(swarm_id, str) or not swarm_id.startswith("sw-"):
        raise DomainError("PROJECT_TEAM_UNAVAILABLE", 409)
    swarm = row(db, "SELECT * FROM swarm_groups WHERE id=? AND owner_id=?", (swarm_id, owner))
    if not swarm or swarm["archived"]:
        raise DomainError("PROJECT_TEAM_UNAVAILABLE", 409)
    target = json.loads(swarm["target_json"])
    if target.get("kind") != "project" or target.get("projectId") != project_id:
        raise DomainError("PROJECT_TEAM_CONFLICT", 409)
    return swarm


def project_main(db, owner, project_id, title, create, *, swarm_id=None, existing_only=False):
    current = row(
        db,
        "SELECT conversation_id FROM project_mains WHERE owner_id=? AND project_id=?",
        (owner, project_id),
    )
    candidate = current["conversation_id"] if current else None
    if not candidate:
        previous = rows(
            db,
            "SELECT p.conversation_id FROM project_conversations p JOIN conversations c ON c.id=p.conversation_id "
            "WHERE p.owner_id=? AND p.project_id=? AND c.deleted_ms IS NULL LIMIT 2",
            (owner, project_id),
        )
        if len(previous) > 1:
            raise DomainError("PROJECT_MAIN_CONFLICT", 409)
        candidate = previous[0]["conversation_id"] if previous else None
    if not candidate:
        if existing_only:
            raise ProjectMainUnbound
        if swarm_id:
            candidate = project_team(db, owner, project_id, swarm_id)["conversation_id"]
    if candidate:
        conversation = owned(db, owner, candidate)
        if row(
            db,
            "SELECT 1 FROM main_conversations WHERE conversation_id=? UNION ALL "
            "SELECT 1 FROM native_sessions WHERE conversation_id=? UNION ALL "
            "SELECT 1 FROM swarm_member_instances WHERE conversation_id=? UNION ALL "
            "SELECT 1 FROM project_conversations WHERE conversation_id=? AND (owner_id!=? OR project_id!=?)",
            (candidate, candidate, candidate, candidate, owner, project_id),
        ):
            raise DomainError("PROJECT_MAIN_CONFLICT", 409)
        for swarm in rows(
            db,
            "SELECT target_json FROM swarm_groups WHERE conversation_id=?",
            (candidate,),
        ):
            target = json.loads(swarm["target_json"])
            if target.get("kind") != "project" or target.get("projectId") != project_id:
                raise DomainError("PROJECT_MAIN_CONFLICT", 409)
    else:
        conversation = create(db, owner, title)
        candidate = conversation["id"]
    db.execute(
        "INSERT OR IGNORE INTO project_conversations VALUES(?,?,?)",
        (candidate, owner, project_id),
    )
    db.execute("INSERT OR IGNORE INTO project_mains VALUES(?,?,?)", (owner, project_id, candidate))
    from roami_agent.storage.swarm_scopes import bind_project_scope

    bind_project_scope(db, owner, project_id, candidate)
    return conversation


async def open_main(
    conversations,
    owner,
    project_id,
    title="New conversation",
    *,
    request_key=None,
    swarm_id=None,
    existing_only=False,
):
    def resolve(db, create, expected_id):
        conversation = project_main(
            db, owner, project_id, title, create, swarm_id=swarm_id, existing_only=existing_only
        )
        if expected_id is not None and conversation["id"] != expected_id:
            raise DomainError("PROJECT_MAIN_CONFLICT", 409)
        return conversation

    return await conversations.create(
        owner,
        title,
        request_key=request_key,
        request_scope={"projectId": project_id},
        resolve_binding=resolve,
    )


def swarm_leader(conversations):
    async def open_leader(owner, name, target):
        if target["kind"] == "project":
            return await open_main(conversations, owner, target["projectId"], name)
        return await conversations.main(owner)

    return open_leader


def assert_main_identity(db, owner, cid, project_id=None):
    from roami_agent.conversation.project_identity import project_conversation_identity

    identity = project_conversation_identity(db, owner, cid)
    if (
        project_id is not None
        and identity["kind"] == "project_main"
        and identity["projectId"] == project_id
    ):
        return
    if (
        project_id is None
        and identity["kind"] in {"conversation", "home_main"}
        and row(
            db,
            "SELECT 1 FROM swarm_groups WHERE owner_id=? AND conversation_id=? AND archived=0 "
            "AND (scope_kind IS NOT NULL OR json_extract(target_json,'$.kind')!='project')",
            (owner, cid),
        )
    ):
        return
    raise DomainError("PROJECT_MAIN_IDENTITY_MISMATCH", 409)


def main_receipt_scope(project_id, cid):
    return ("project", project_id) if project_id else ("conversation", cid)
