"""Read private execution provenance from the applied steering receipt."""

from roami_agent.storage.database import row

PRIVATE_VERIFICATION = "task.private_verification"


def private_round(db, task_id, revision):
    if not task_id or type(revision) is not int:
        return False
    # Continued executions and descendants can still receive the earlier private context.
    return (
        row(
            db,
            "WITH RECURSIVE lineage(id,revision,parent_id,parent_revision) AS ("
            "SELECT id,?,parent_task_id,json_extract(intent_json,'$.parentTaskRevision') "
            "FROM tasks WHERE id=? UNION "
            "SELECT p.id,COALESCE(l.parent_revision,1),p.parent_task_id,"
            "json_extract(p.intent_json,'$.parentTaskRevision') FROM tasks p JOIN lineage l ON p.id=l.parent_id) "
            "SELECT 1 FROM lineage l JOIN task_attempts a ON a.task_id=l.id AND a.task_revision<=l.revision "
            "JOIN jobs j ON j.id=substr(a.launch_id,length('task-revision:')+1) AND j.aggregate_id=l.id "
            "WHERE j.kind='task.steer' AND j.state='done' AND json_extract(j.payload_json,'$.runId')=a.id "
            "AND json_extract(j.payload_json,'$.appliedRevision')=a.task_revision "
            "AND json_type(j.payload_json,'$.privateMemberId')='text' LIMIT 1",
            (revision, task_id),
        )
        is not None
    )


def private_completion(db, payload):
    if not isinstance(payload, dict) or not payload.get("taskId"):
        return False
    revision = payload.get("taskRevision")
    if revision is None and payload.get("runId"):
        attempt = row(
            db,
            "SELECT task_revision FROM task_attempts WHERE id=? AND task_id=?",
            (payload["runId"], payload["taskId"]),
        )
        revision = attempt["task_revision"] if attempt else None
    return private_round(db, payload["taskId"], revision)


def public_completion(payload):
    result = payload.get("result")
    result = result if isinstance(result, dict) else {}
    return {
        **{
            key: payload[key]
            for key in ("taskId", "taskRevision", "runId", "state", "executionState")
            if key in payload
        },
        "result": {
            key: result[key]
            for key in ("outcomeKnown", "inputStopped", "executionStarted", "cancellationRequested")
            if type(result.get(key)) is bool
        },
    }
