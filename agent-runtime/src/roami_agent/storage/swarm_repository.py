"""Owned collaboration records; execution state remains in Tasks."""

import hashlib
import json

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import event, row, rows
from roami_agent.storage.native_interaction import native_interaction_code
from roami_agent.storage.swarm_private_rounds import private_completion, private_round
from roami_agent.storage.swarm_scopes import legacy_receipt_in_scope, project_scope, require_scope
from roami_agent.storage.transcript_repository import owned


def group(db, owner, swarm_id):
    value = row(db, "SELECT * FROM swarm_groups WHERE id=? AND owner_id=?", (swarm_id, owner))
    if not value:
        raise DomainError("SWARM_NOT_FOUND", 404)
    owned(db, owner, value["conversation_id"])
    if value["scope_kind"] == "project" and (
        project_scope(db, owner, value["conversation_id"], json.loads(value["target_json"]))
        != value["scope_id"]
    ):
        raise DomainError("SWARM_PROJECT_SCOPE_CONFLICT", 409)
    return value


def team_conversations(db, team):
    return [
        team["conversation_id"],
        *(
            item["conversation_id"]
            for item in rows(
                db,
                "SELECT i.conversation_id FROM swarm_member_instances i JOIN swarm_members m "
                "ON m.id=i.member_id WHERE m.swarm_id=? AND i.owner_id=? ORDER BY i.member_id",
                (team["id"], team["owner_id"]),
            )
        ),
    ]


def scope_view(team):
    kind, ident = team["scope_kind"], team["scope_id"]
    if kind == "project":
        return {"kind": kind, "projectId": ident}
    if kind:
        return {"kind": kind, "id": ident}
    return {
        "kind": "unbound" if json.loads(team["target_json"]).get("kind") == "project" else "general"
    }


def receipt(db, owner, key, payload, write, *, swarm_id=None, scope=None):
    if not isinstance(key, str) or not key.strip() or len(key) > 200:
        raise DomainError("INVALID_REQUEST_KEY")
    digest = hashlib.sha256(encoded(payload).encode()).hexdigest()
    value = group(db, owner, swarm_id) if swarm_id else None
    kind, ident = (value["scope_kind"], value["scope_id"]) if value else (scope or (None, None))
    kind, ident = kind or "", ident or ""
    prior = row(
        db,
        "SELECT * FROM swarm_commands WHERE owner_id=? AND scope_kind=? AND scope_id=? AND command_key=?",
        (owner, kind, ident, key),
    )
    if kind == "project":
        legacy = row(
            db,
            "SELECT * FROM swarm_commands WHERE owner_id=? AND scope_kind='' AND scope_id='' AND command_key=?",
            (owner, key),
        )
        if legacy and legacy_receipt_in_scope(db, owner, ident, legacy):
            if prior and (prior["digest"], prior["receipt_json"]) != (
                legacy["digest"],
                legacy["receipt_json"],
            ):
                raise DomainError("REQUEST_KEY_CONFLICT", 409)
            prior = legacy
    if prior:
        if prior["digest"] != digest:
            raise DomainError("REQUEST_KEY_CONFLICT", 409)
        return json.loads(prior["receipt_json"])
    if value:
        require_scope(value)
    result = write()
    db.execute(
        "INSERT INTO swarm_commands(owner_id,command_key,digest,receipt_json,scope_kind,scope_id) VALUES(?,?,?,?,?,?)",
        (owner, key, digest, encoded(result), kind, ident),
    )
    return result


def changed(db, value, kind="swarm.changed"):
    db.execute("UPDATE swarm_groups SET updated_ms=? WHERE id=?", (now_ms(), value["id"]))
    event(
        db, value["conversation_id"], kind, {"swarmId": value["id"], "revision": value["revision"]}
    )


def enqueue(db, swarm_id, key):
    db.execute(
        "INSERT OR IGNORE INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
        "SELECT ?,'swarm.advance',?,?,?,'queued',? WHERE NOT EXISTS ("
        "SELECT 1 FROM jobs WHERE kind='swarm.advance' AND aggregate_id=? AND state='queued')",
        (identity(), swarm_id, "swarm:" + key, encoded({}), now_ms(), swarm_id),
    )


def work_state(db, item):
    if item["dispatch_error"]:
        return "blocked", None
    if not item["task_id"]:
        return "queued", None
    task = row(db, "SELECT * FROM tasks WHERE id=?", (item["task_id"],))
    attempt = row(
        db,
        "SELECT * FROM task_attempts WHERE task_id=? AND task_revision=? ORDER BY attempt_no DESC LIMIT 1",
        (task["id"], task["revision"]),
    )
    state = task["state"]
    if attempt and attempt["state"] == "unknown":
        state = "unknown"
    if task["revision"] < item["required_task_revision"]:
        state = "blocked"
    return state, task


def dependency_task_ready(db, dep):
    upstream = row(
        db,
        "SELECT t.*,w.required_task_revision FROM swarm_work_items w LEFT JOIN tasks t ON t.id=w.task_id WHERE w.id=?",
        (dep["upstream_id"],),
    )
    if (
        not upstream
        or upstream["state"] != "succeeded"
        or upstream["revision"] != dep["task_revision"]
        or upstream["revision"] < upstream["required_task_revision"]
    ):
        return False
    return not dep["artifact_id"] or bool(
        row(
            db,
            "SELECT a.id FROM artifacts a JOIN task_attempts r ON r.id=json_extract(a.metadata_json,'$.runId') WHERE a.id=? AND a.task_id=? AND r.task_id=a.task_id AND r.task_revision=? AND a.purged_ms IS NULL AND a.deleted_ms IS NULL",
            (dep["artifact_id"], upstream["id"], upstream["revision"]),
        )
    )


def dependency_ready(db, dep, *, cache=None):
    if not dependency_task_ready(db, dep):
        return False
    cache = {} if cache is None else cache
    root = dep["upstream_id"]
    visiting = set()
    pending = [(root, None)]
    while pending:
        ident, parents = pending.pop()
        if ident in cache:
            continue
        if parents is not None:
            visiting.discard(ident)
            cache[ident] = all(cache.get(parent["upstream_id"], False) for parent in parents)
        elif ident in visiting:
            cache[ident] = False
        else:
            parents = rows(db, "SELECT * FROM swarm_dependencies WHERE work_id=?", (ident,))
            if not all(dependency_task_ready(db, parent) for parent in parents):
                cache[ident] = False
                continue
            visiting.add(ident)
            pending.append((ident, parents))
            pending.extend((parent["upstream_id"], None) for parent in parents)
    return cache[root]


def task_dependencies_ready(db, task):
    work = row(db, "SELECT * FROM swarm_work_items WHERE task_id=?", (task["id"],))
    if not work:
        return True
    if task["revision"] < work["required_task_revision"]:
        return False
    cache = {}
    return all(
        dependency_ready(db, dep, cache=cache)
        for dep in rows(db, "SELECT * FROM swarm_dependencies WHERE work_id=?", (work["id"],))
    )


def team_work_state(work, active_work, *, missing_roles=False):
    all_ids = {item["id"] for item in active_work}
    graph = {item["id"]: [dep["upstreamId"] for dep in item["dependencies"]] for item in work}

    def covers(ident):
        reached = set()
        pending = list(graph[ident])
        while pending:
            upstream = pending.pop()
            if upstream in reached:
                continue
            reached.add(upstream)
            pending.extend(graph.get(upstream, []))
        return all_ids - {ident} <= reached

    states = [item["state"] for item in active_work]
    if missing_roles:
        states.append("blocked")
    if not states:
        return "planning"
    if all(st == "succeeded" for st in states):
        return (
            "done"
            if any(item["integration"] and covers(item["id"]) for item in active_work)
            else "review"
        )
    if all(st in {"succeeded", "cancelled"} for st in states):
        return "cancelled"
    if any(st in {"failed", "blocked", "unknown", "interrupted"} for st in states):
        return "blocked"
    if any(st in {"verifying", "waiting_user"} for st in states):
        return "review"
    return "running"


def apply_current_work(value, members):
    if value["memberProtocol"] != 1:
        unavailable_current_work(value)
        return
    registered = [
        member
        for member in value["members"]
        if member["id"] in members and members[member["id"]] == member["executor"]
    ]
    current_ids = {member["workId"] for member in registered if member["workId"]}
    active_work = [item for item in value["work"] if item["id"] in current_ids]
    states = {item["state"] for item in active_work}
    state = next((st for st in ("running", "preparing", "cancelling") if st in states), None)
    if state is None:
        state = team_work_state(
            value["work"], active_work, missing_roles=len(registered) < len(members)
        )
        if state == "running":
            state = "queued"
    value.update(
        currentMemberIds=[member["id"] for member in registered],
        currentWorkIds=[item["id"] for item in active_work],
        state=state,
    )


def unavailable_current_work(value):
    value.update(state="unknown", currentMemberIds=None, currentWorkIds=None)


def post_rows(db, conversation_id, swarm_id, *, before=None, after=None, limit=100):
    cursor_clause = (
        "AND p.id > ?" if after is not None else "AND p.id < ?" if before is not None else ""
    )
    order = "ASC" if after is not None else "DESC"
    params = [conversation_id, swarm_id]
    if cursor_clause:
        params.append(after if after is not None else before)
    params.append(limit)
    posts = rows(
        db,
        "SELECT p.id,p.author,p.text,p.task_id AS taskId,p.created_ms AS createdMs,"
        "CASE WHEN r.author_kind IN ('member','main') OR p.author!='human' OR p.turn_id IS NOT NULL OR p.delivery_json IS NOT NULL "
        "THEN 'accepted' ELSE 'pending' END AS deliveryState,"
        "t.id AS mainTurnId,t.state AS mainTurnState,r.kind,r.author_kind AS authorKind,r.reply_to_post_id AS replyTo,"
        "r.recipient_member_id AS recipientMemberId,r.source_task_revision AS sourceRevision,r.source_run_id AS sourceRunId "
        "FROM swarm_posts p LEFT JOIN swarm_post_routes r ON r.post_id=p.id "
        "LEFT JOIN turns t ON t.id=p.turn_id AND t.conversation_id=? "
        "AND p.author='human' AND p.task_id IS NULL "
        "AND json_extract(CASE WHEN json_valid(p.delivery_json) THEN p.delivery_json ELSE '{}' END,'$.kind')='message' "
        "WHERE p.swarm_id=? AND p.private_member_id IS NULL "
        + cursor_clause
        + f" ORDER BY p.id {order} LIMIT ?",
        params,
    )
    if after is None:
        posts.reverse()
    deliveries = {}
    for item in rows(
        db,
        "SELECT i.post_id AS postId,i.main_conversation_id AS mainConversationId,i.member_id AS memberId,"
        "i.read_ms AS readMs,i.handled_post_id AS replyPostId FROM swarm_inbox i "
        "WHERE i.post_id IN (SELECT value FROM json_each(?))",
        (encoded([post["id"] for post in posts]),),
    ):
        deliveries.setdefault(item.pop("postId"), []).append(item)
    for post in posts:
        post["kind"] = post["kind"] or "progress"
        post["inbox"] = deliveries.get(post["id"], [])
        turn_id = post.pop("mainTurnId")
        turn_state = post.pop("mainTurnState")
        if turn_id:
            post["mainTurn"] = {
                "id": turn_id,
                "conversationId": conversation_id,
                "state": turn_state,
            }
    return posts


def post_item(db, conversation_id, swarm_id, post_id):
    posts = rows(
        db,
        "SELECT p.id,p.author,p.text,p.task_id AS taskId,p.created_ms AS createdMs,"
        "CASE WHEN r.author_kind IN ('member','main') OR p.author!='human' OR p.turn_id IS NOT NULL OR p.delivery_json IS NOT NULL "
        "THEN 'accepted' ELSE 'pending' END AS deliveryState,"
        "t.id AS mainTurnId,t.state AS mainTurnState,r.kind,r.author_kind AS authorKind,r.reply_to_post_id AS replyTo,"
        "r.recipient_member_id AS recipientMemberId,r.source_task_revision AS sourceRevision,r.source_run_id AS sourceRunId "
        "FROM swarm_posts p LEFT JOIN swarm_post_routes r ON r.post_id=p.id "
        "LEFT JOIN turns t ON t.id=p.turn_id AND t.conversation_id=? "
        "AND p.author='human' AND p.task_id IS NULL "
        "AND json_extract(CASE WHEN json_valid(p.delivery_json) THEN p.delivery_json ELSE '{}' END,'$.kind')='message' "
        "WHERE p.swarm_id=? AND p.id=? AND p.private_member_id IS NULL LIMIT 1",
        (conversation_id, swarm_id, post_id),
    )
    if not posts:
        return None
    post = posts[0]
    deliveries = rows(
        db,
        "SELECT i.main_conversation_id AS mainConversationId,i.member_id AS memberId,"
        "i.read_ms AS readMs,i.handled_post_id AS replyPostId FROM swarm_inbox i "
        "WHERE i.post_id=?",
        (post["id"],),
    )
    post["kind"] = post["kind"] or "progress"
    post["inbox"] = deliveries
    turn_id = post.pop("mainTurnId")
    turn_state = post.pop("mainTurnState")
    if turn_id:
        post["mainTurn"] = {
            "id": turn_id,
            "conversationId": conversation_id,
            "state": turn_state,
        }
    return post


def post_page(db, team, *, before=None, after=None, limit=50):
    swarm_id = team["id"]
    posts = post_rows(
        db, team["conversation_id"], swarm_id, before=before, after=after, limit=limit + 1
    )
    has_more = len(posts) > limit
    if has_more:
        posts = posts[:limit] if after is not None else posts[-limit:]
    return {
        "swarmId": swarm_id,
        "posts": posts,
        "hasMore": has_more,
        "oldestId": posts[0]["id"] if posts else None,
        "latestId": posts[-1]["id"] if posts else None,
    }


def snapshot(db, owner, swarm_id, *, work_pause_view):
    value = group(db, owner, swarm_id)
    work = rows(db, "SELECT * FROM swarm_work_items WHERE swarm_id=? ORDER BY rowid", (swarm_id,))
    dependency_cache = {}
    for item in work:
        item["deliverables"] = json.loads(item.pop("deliverables_json"))
        item["dependencies"] = rows(
            db,
            "SELECT upstream_id AS upstreamId,task_revision AS revision,artifact_id AS artifactId FROM swarm_dependencies WHERE work_id=?",
            (item["id"],),
        )
        item["state"], task = work_state(db, item)
        item["revision"] = task["revision"] if task else None
        private = bool(task and private_round(db, task["id"], task["revision"]))
        item["attempt"] = (
            row(
                db,
                "SELECT id AS runId,state,session_id AS sessionId,finished_ms AS finishedMs,"
                "CASE WHEN NOT ? THEN substr(json_extract(result_json,'$.summary'),1,800) END AS summary "
                "FROM task_attempts WHERE task_id=? AND task_revision=? ORDER BY attempt_no DESC LIMIT 1",
                (private, task["id"], task["revision"]),
            )
            if task
            else None
        )
        if item["state"] == "running" and item["attempt"] and item["attempt"]["state"] == "running":
            code = native_interaction_code(
                db, task["id"], item["attempt"]["runId"], task["revision"]
            )
            if code:
                item["attempt"]["interactionCode"] = code
        from roami_agent.storage.swarm_evidence import evidence

        attempt = (
            row(db, "SELECT * FROM task_attempts WHERE id=?", (item["attempt"]["runId"],))
            if item["attempt"]
            else None
        )
        accepted = (
            row(
                db,
                "SELECT json_extract(payload_json,'$.result.verification') AS verification FROM events "
                "WHERE task_id=? AND json_extract(payload_json,'$.runId')=? "
                "AND kind IN ('task.succeeded','task.waiting_user','task.failed','task.interrupted') ORDER BY id DESC LIMIT 1",
                (task["id"], attempt["id"]),
            )
            if task and attempt and not private
            else None
        )
        item["evidence"] = {
            "artifacts": evidence(db, task, attempt) if task and attempt and not private else [],
            "verification": json.loads(accepted["verification"])
            if accepted and accepted["verification"]
            else None,
        }
        stale = any(
            not dependency_ready(
                db,
                {
                    "upstream_id": dep["upstreamId"],
                    "task_revision": dep["revision"],
                    "artifact_id": dep["artifactId"],
                },
                cache=dependency_cache,
            )
            for dep in item["dependencies"]
        )
        unhealthy = any(
            (
                upstream := row(
                    db,
                    "SELECT t.state,t.revision FROM swarm_work_items w LEFT JOIN tasks t ON t.id=w.task_id WHERE w.id=?",
                    (dep["upstreamId"],),
                )
            )
            and (
                upstream["state"] in {"failed", "interrupted", "cancelled", "waiting_user"}
                or upstream["revision"]
                and upstream["revision"] != dep["revision"]
            )
            for dep in item["dependencies"]
        )
        if (
            task
            and task["revision"] < item["required_task_revision"]
            or stale
            and (item["task_id"] or unhealthy)
        ):
            item["state"] = "blocked"
            item["dispatch_error"] = item["dispatch_error"] or "SWARM_DEPENDENCY_NOT_VERIFIED"
    from roami_agent.storage.swarm_members import member_list

    members = member_list(db, swarm_id, work)
    retired = [member for member in members if member["retiredAtMs"] is not None]
    retired_work_ids = {member["workId"] for member in retired}
    active_work = [item for item in work if item["id"] not in retired_work_ids]
    state = team_work_state(work, active_work)
    sequence = db.execute(
        "SELECT COALESCE(MAX(id),0) FROM events WHERE conversation_id=?",
        (value["conversation_id"],),
    ).fetchone()[0]
    posts = post_rows(db, value["conversation_id"], swarm_id, limit=100)
    main_messages = rows(
        db,
        "SELECT m.id,m.role,substr(json_extract(native_content(m.content_json),'$.text'),1,16000) AS text,"
        "m.created_ms AS createdMs,(SELECT json_extract(j.payload_json,'$.completion') FROM jobs j "
        "WHERE j.aggregate_id=m.turn_id AND j.kind='turn.run' AND json_type(j.payload_json,'$.completion')='object' "
        "ORDER BY j.rowid LIMIT 1) AS completion FROM messages m "
        "WHERE m.turn_id IN (SELECT turn_id FROM swarm_posts WHERE swarm_id=? AND turn_id IS NOT NULL "
        "AND author='human' AND task_id IS NULL AND private_member_id IS NULL "
        "UNION SELECT j.aggregate_id FROM jobs j WHERE j.kind='turn.run' "
        "AND json_extract(j.payload_json,'$.completion.taskId') IN (SELECT task_id FROM swarm_work_items WHERE swarm_id=?)) "
        "AND m.role='assistant' AND m.deleted_ms IS NULL ORDER BY m.created_ms DESC LIMIT 50",
        (swarm_id, swarm_id),
    )[::-1]
    main_messages = [
        message
        for message in main_messages
        if not private_completion(db, json.loads(message.pop("completion") or "null"))
    ]
    main_turn = row(
        db,
        "SELECT id,state FROM turns WHERE conversation_id=? "
        "ORDER BY CASE state WHEN 'running' THEN 0 WHEN 'queued' THEN 1 ELSE 2 END,created_ms DESC,rowid DESC LIMIT 1",
        (value["conversation_id"],),
    )
    if main_turn and main_turn["state"] == "running":
        submission = row(
            db,
            "SELECT json_extract(e.payload_json,'$.state') AS state,e.created_ms AS observedAtMs "
            "FROM events e JOIN turns t ON t.id=e.turn_id JOIN conversations c ON c.id=t.conversation_id "
            "AND c.active_branch_id=t.branch_id WHERE e.turn_id=? AND c.id=? "
            "AND e.kind='turn.native_delivery' AND json_extract(e.payload_json,'$.leaseEpoch')=t.lease_epoch "
            "ORDER BY e.id DESC LIMIT 1",
            (main_turn["id"], value["conversation_id"]),
        )
    else:
        submission = None
    model_wait = (
        row(
            db,
            "SELECT j.available_ms AS retryAtMs FROM jobs j "
            "JOIN swarm_coordination_batches b ON b.turn_id=j.aggregate_id "
            "JOIN swarm_goal_delegations d ON d.id=b.delegation_id AND d.swarm_id=b.swarm_id "
            "JOIN turns t ON t.id=b.turn_id "
            "JOIN conversations c ON c.id=t.conversation_id AND c.active_branch_id=t.branch_id "
            "WHERE j.kind='turn.run' AND j.aggregate_id=? AND j.state='queued' "
            "AND b.swarm_id=? AND d.revoked_ms IS NULL AND c.deleted_ms IS NULL "
            "AND json_extract(j.payload_json,'$.coordinationBatchId')=b.id "
            "AND json_extract(j.payload_json,'$.nativeRouteRetry')>0",
            (main_turn["id"], swarm_id),
        )
        if main_turn
        and main_turn["state"] == "queued"
        and not value["paused"]
        and not value["archived"]
        else None
    )
    recent_direct_messages = rows(
        db,
        "SELECT p.id,p.author,r.author_kind AS authorKind,r.author_member_id AS authorMemberId,"
        "CASE WHEN r.recipient_member_id IS NULL AND r.author_member_id=p.private_member_id "
        "THEN 'main' ELSE p.private_member_id END AS recipientMemberId,"
        "CASE WHEN r.recipient_member_id IS NULL AND r.author_member_id=p.private_member_id "
        "THEN 'main' ELSE COALESCE(rm.name,p.private_member_id) END AS recipientName,"
        "substr(p.text,1,240) AS text,p.created_ms AS createdMs "
        "FROM swarm_posts p "
        "JOIN swarm_post_routes r ON r.post_id=p.id AND r.swarm_id=p.swarm_id "
        "LEFT JOIN swarm_members rm ON rm.id=p.private_member_id AND rm.swarm_id=p.swarm_id "
        "WHERE p.swarm_id=? AND p.private_member_id IS NOT NULL "
        "AND p.delivery_json IS NOT NULL AND r.author_kind!='human' "
        "ORDER BY p.id DESC LIMIT 20",
        (swarm_id,),
    )[::-1]
    work_pause = work_pause_view(db, swarm_id)
    return {
        "id": swarm_id,
        "name": value["name"],
        "logo": value["logo"],
        "scope": scope_view(value),
        "goal": value["goal"],
        "engine": "roami_v2",
        "mainConversationId": value["conversation_id"],
        "target": json.loads(value["target_json"]),
        "revision": value["revision"],
        "paused": bool(value["paused"]),
        "workPause": work_pause,
        "autoWakePaused": bool(value["paused"] or work_pause is not None),
        "archived": bool(value["archived"]),
        "state": state,
        "sequence": sequence,
        "work": work,
        "members": [member for member in members if member["retiredAtMs"] is None],
        "retiredMembers": retired,
        "memberProtocol": value["member_protocol"],
        "memberYieldSupported": True,
        "posts": posts,
        "recentDirectMessages": recent_direct_messages,
        "mainMessages": main_messages,
        "mainState": main_turn["state"] if main_turn else "idle",
        "mainSubmission": submission
        if submission and submission["state"] == "awaiting_native"
        else None,
        "mainModelWait": model_wait,
    }
