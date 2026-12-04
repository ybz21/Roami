"""Prove the original member's applied execution identity; this grants no publish rights."""

import json

from roami_agent.protocol.errors import DomainError
from roami_agent.spi import ScopeAccess, assert_dispatch_authorized, current_delegation


def publisher_identity(db, owner, scope, actor):
    if (
        type(actor.get("revision")) is not int
        or actor["revision"] < 1
        or type(scope.get("steerSourceRevision")) is not int
        or scope["steerSourceRevision"] < 1
    ):
        raise DomainError("INVALID_PUBLICATION_EXECUTION_IDENTITY")
    goal = current_delegation(db, owner, scope["swarmId"], scope["delegationId"])
    if goal["projectId"] != scope["projectId"] or scope["memberId"] not in json.loads(
        goal["member_ids_json"]
    ):
        raise DomainError("PUBLICATION_PROJECT_SCOPE_CONFLICT", 403)
    task = ScopeAccess.current_member_task(
        db, scope["memberId"], scope["swarmId"], scope["taskId"], owner, goal["mainConversationId"]
    )
    run = ScopeAccess.latest_attempt(db, scope["taskId"], actor["revision"])
    if (
        not task
        or not run
        or actor["taskId"] != task["id"]
        or task["revision"] != actor["revision"]
        or run["id"] != actor["runId"]
        or task["state"] != "running"
        or run["state"] != "running"
    ):
        raise DomainError("PUBLICATION_PUBLISHER_NOT_CURRENT", 409)
    authorization = json.loads(task["intent_json"]).get("coordinationAuthorization")
    if (
        not authorization
        or authorization.get("operationId") != scope["operationId"]
        or authorization.get("sourceTaskRevision") != scope["steerSourceRevision"]
        or authorization.get("sourceRunId") != scope["steerSourceRunId"]
        or authorization.get("memberId") != scope["memberId"]
    ):
        raise DomainError("PUBLICATION_OPERATION_SCOPE_CONFLICT", 409)
    job = ScopeAccess.applied_steer(db, scope["operationId"], task["id"])
    payload = json.loads(job["payload_json"]) if job else {}
    if (
        payload.get("status") != "applied"
        or payload.get("appliedRevision") != actor["revision"]
        or payload.get("runId") != actor["runId"]
        or run["launch_id"] != "task-revision:" + scope["operationId"]
    ):
        raise DomainError("PUBLICATION_OPERATION_NOT_APPLIED", 409)
    assert_dispatch_authorized(db, task, run)
    return {
        "projectId": scope["projectId"],
        "swarmId": scope["swarmId"],
        "memberId": scope["memberId"],
        "taskId": task["id"],
        "revision": actor["revision"],
        "runId": run["id"],
        "operationId": job["id"],
    }
