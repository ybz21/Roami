"""Member message formatting, wakeup/steering, inbox draining, and chat target delivery."""

import hashlib
import json

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_repository import enqueue, group, post_item, receipt
from roami_agent.storage.swarm_scopes import require_scope

CHAT_MEMBER_ACCEPTANCE = "Respond clearly to the message and share verifiable outputs in the group."
DEAD_SESSION_FAILURE_CODES = frozenset({"SESSION_TARGET_NOT_FOUND", "TASK_SESSION_CLOSED"})


def is_dead_or_unstarted_failure(task_state, run, result):
    if task_state != "failed" or not isinstance(result, dict):
        return False
    if result.get("outcomeKnown") is False or result.get("inputStopped") is False:
        return False
    return (
        str(result.get("summary") or "").strip() in DEAD_SESSION_FAILURE_CODES
        or result.get("executionStarted") is False
        or (run is not None and run["executor_kind"] == "cli" and run["session_id"] is None)
    )


def _changed(*args, **kwargs):
    from roami_agent.dispatch import swarm_plans

    return swarm_plans.changed(*args, **kwargs)


def latest_broadcast(db, team, post_id):
    post = post_item(db, team["conversation_id"], team["id"], post_id)
    if not post:
        return None
    sequence = db.execute(
        "SELECT COALESCE(MAX(id),0) FROM events WHERE conversation_id=?",
        (team["conversation_id"],),
    ).fetchone()[0]
    return sequence, post


def ensure_team_origin(db, team, text, recipient_id=None):
    if team["origin_message_id"]:
        return team["origin_message_id"]
    from roami_agent.storage.transcript_repository import message as append_message

    conv = row(
        db,
        "SELECT active_branch_id FROM conversations WHERE id=?",
        (team["conversation_id"],),
    )
    if not conv:
        raise DomainError("CONVERSATION_NOT_FOUND", 404)
    payload = {"text": text, "swarmId": team["id"]}
    if recipient_id:
        payload["recipientMemberId"] = recipient_id
    origin_mid = append_message(
        db,
        team["conversation_id"],
        conv["active_branch_id"],
        "user",
        payload,
    )
    db.execute("UPDATE swarm_groups SET origin_message_id=? WHERE id=?", (origin_mid, team["id"]))
    team["origin_message_id"] = origin_mid
    return origin_mid


def assign_member_work_in_transaction(db, team, member, text, *, detach_closed_task=False):
    from roami_agent.storage.task_session_closures import session_closure

    sid = team["id"]
    existing = (
        row(
            db,
            "SELECT * FROM swarm_work_items WHERE id=? AND swarm_id=?",
            (member["current_work_id"], sid),
        )
        if member["current_work_id"]
        else None
    )
    if existing and existing["task_id"]:
        closure = session_closure(db, existing["task_id"])
        if detach_closed_task or (closure and closure["state"] in {"closing", "closed"}):
            next_gen = max(member["execution_generation"], existing["execution_generation"]) + 1
            db.execute(
                "UPDATE swarm_members SET execution_generation=? WHERE id=?",
                (next_gen, member["id"]),
            )
            member["execution_generation"] = next_gen
            db.execute(
                "UPDATE swarm_work_items SET task_id=NULL,dispatch_error=NULL,"
                "required_task_revision=1,execution_generation=? WHERE id=?",
                (next_gen, existing["id"]),
            )
            if member["executor"] == "native":
                from roami_agent.storage.member_instances import ensure_native_instance

                db.execute(
                    "DELETE FROM swarm_member_instances WHERE member_id=? AND task_id IS NOT NULL",
                    (member["id"],),
                )
                ensure_native_instance(
                    db, row(db, "SELECT * FROM swarm_members WHERE id=?", (member["id"],))
                )
            existing["task_id"] = None
        else:
            return existing, True
    ensure_team_origin(db, team, text, member["id"])
    duty = (member["duty"] or "").strip()
    goal = f"职责：{duty}\n\n{text}" if duty else text
    acceptance = CHAT_MEMBER_ACCEPTANCE
    title = member["name"][:80]
    if existing:
        work_id = existing["id"]
        db.execute(
            "UPDATE swarm_work_items SET executor=?,model=?,title=?,goal=?,acceptance=?,"
            "dispatch_error=NULL,required_task_revision=1,execution_generation=? WHERE id=?",
            (
                member["executor"],
                member["model"],
                title,
                goal,
                acceptance,
                member["execution_generation"],
                work_id,
            ),
        )
    else:
        work_id = identity()
        db.execute(
            "INSERT INTO swarm_work_items(id,swarm_id,member_name,executor,title,goal,"
            "acceptance,integration,deliverables_json) VALUES(?,?,?,?,?,?,?,0,'[]')",
            (work_id, sid, member["name"], member["executor"], title, goal, acceptance),
        )
        db.execute(
            "UPDATE swarm_work_items SET model=?,execution_generation=? WHERE id=?",
            (member["model"], member["execution_generation"], work_id),
        )
        db.execute("INSERT INTO swarm_member_work VALUES(?,?)", (member["id"], work_id))
        db.execute(
            "UPDATE swarm_members SET current_work_id=? WHERE id=?",
            (work_id, member["id"]),
        )
        member["current_work_id"] = work_id
    enqueue(db, sid, identity())
    return row(db, "SELECT * FROM swarm_work_items WHERE id=?", (work_id,)), False


def chat_sender_label(author):
    if author == "human":
        return "用户"
    if author == "main":
        return "Main"
    return author


def format_swarm_chat_message(author, text, *, private=False):
    body = text.strip()
    if private and author == "human":
        return body
    sender = chat_sender_label(author)
    if private:
        return (
            f"{sender} 给你发了私信：\n{body}\n\n"
            f'（回复对方用 `roami swarm say --to {author} "回复内容"`，发群里用 `roami swarm say "回复内容"`）'
        )
    return (
        f"在群聊里，{sender} 找了你：\n{body}\n\n"
        '（群里回复用 `roami swarm say "回复内容"`，私信他人用 `roami swarm say --to 对方名 "私信内容"`）'
    )


def wake_member_for_message(
    db,
    owner,
    team,
    member_id,
    text,
    steer_key,
    *,
    interrupt_active=True,
    private=False,
):
    from roami_agent.conversation.activity_events import activity_event as emit_event
    from roami_agent.dispatch.task_cancellation import request_task_cancellation
    from roami_agent.storage.swarm_members import pending_member_model_selection
    from roami_agent.storage.task_session_closures import session_closure
    from roami_agent.storage.transcript_repository import message as append_message

    stable = {"succeeded", "failed", "cancelled", "interrupted", "waiting_user"}
    member = row(
        db, "SELECT * FROM swarm_members WHERE swarm_id=? AND id=?", (team["id"], member_id)
    )
    if not member:
        raise DomainError("SWARM_MEMBER_NOT_FOUND", 404)
    if member["retired_ms"] is not None:
        raise DomainError("SWARM_MEMBER_RETIRED", 409)
    if member["intake_paused"]:
        raise DomainError("SWARM_MEMBER_INTAKE_PAUSED", 409)
    work, has_task = assign_member_work_in_transaction(db, team, member, text)
    if not has_task:
        return {
            "memberId": member["id"],
            "workId": work["id"],
            "taskId": None,
            "action": "assigned",
        }
    task = row(db, "SELECT * FROM tasks WHERE id=? AND owner_id=?", (work["task_id"], owner))
    if not task:
        work, _ = assign_member_work_in_transaction(db, team, member, text, detach_closed_task=True)
        return {
            "memberId": member["id"],
            "workId": work["id"],
            "taskId": None,
            "action": "assigned",
        }
    closure = session_closure(db, task["id"])
    if closure and closure["state"] in {"closing", "closed"}:
        work, _ = assign_member_work_in_transaction(db, team, member, text, detach_closed_task=True)
        return {
            "memberId": member["id"],
            "workId": work["id"],
            "taskId": None,
            "action": "assigned",
        }
    if not interrupt_active and task["state"] not in stable:
        return {
            "memberId": member["id"],
            "workId": work["id"],
            "taskId": task["id"],
            "action": "queued",
        }
    if (
        row(
            db,
            "SELECT id FROM jobs WHERE kind='task.steer' AND aggregate_id=? AND state='queued'",
            (task["id"],),
        )
        or pending_member_model_selection(db, task["id"])
        or row(
            db,
            "SELECT 1 FROM context_omissions WHERE owner_id=? AND message_id=?",
            (owner, task["origin_message_id"]),
        )
    ):
        return {
            "memberId": member["id"],
            "workId": work["id"],
            "taskId": task["id"],
            "action": "queued",
        }
    if task["state"] in stable:
        run = row(
            db,
            "SELECT * FROM task_attempts WHERE task_id=? AND task_revision=? ORDER BY attempt_no DESC LIMIT 1",
            (task["id"], task["revision"]),
        )
        result = json.loads(run["result_json"]) if run and run["result_json"] else {}
        if is_dead_or_unstarted_failure(task["state"], run, result):
            work, _ = assign_member_work_in_transaction(
                db, team, member, text, detach_closed_task=True
            )
            return {
                "memberId": member["id"],
                "workId": work["id"],
                "taskId": None,
                "action": "assigned",
            }
        if (
            result.get("outcomeKnown") is False
            or result.get("inputStopped") is False
            or (
                run
                and run["state"] == "unknown"
                and (run["executor_kind"] == "cli" or task["target_json"])
            )
        ):
            return {
                "memberId": member["id"],
                "workId": work["id"],
                "taskId": task["id"],
                "action": "queued",
            }
    dedupe = "task.steer:" + owner + ":" + steer_key
    if row(db, "SELECT id FROM jobs WHERE dedupe_key=?", (dedupe,)):
        return {
            "memberId": member["id"],
            "workId": work["id"],
            "taskId": task["id"],
            "action": "steered",
        }
    intent = json.loads(task["intent_json"])
    operation = identity()
    goal = intent["goal"] + "\n\nAdditional user requirements:\n" + text
    mid = (
        task["origin_message_id"]
        if private
        else append_message(
            db,
            task["origin_conversation_id"],
            task["origin_branch_id"],
            "user",
            {
                "text": text,
                "displayText": text,
                "taskSteer": task["id"],
                "operationId": operation,
                "taskRevision": task["revision"],
            },
        )
    )
    payload = {
        "expectedRevision": task["revision"],
        "text": text,
        "executionText": text,
        "promptMode": "chat",
        "attachments": [],
        "goal": goal,
        "messageId": mid,
        "status": "stopping",
        "stateAtRequest": task["state"],
        **({"privateMemberId": member["id"]} if private else {}),
    }
    db.execute(
        "INSERT INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
        "VALUES(?,'task.steer',?,?,?,'queued',?)",
        (operation, task["id"], dedupe, encoded(payload), now_ms()),
    )
    emit_event(
        db,
        task["origin_conversation_id"],
        "task.steer_requested",
        {
            "taskId": task["id"],
            "operationId": operation,
            "revision": task["revision"],
            "messageId": mid,
        },
        task_id=task["id"],
        message_id=mid,
    )
    if task["state"] not in stable:
        request_task_cancellation(db, owner, task["id"])
    else:
        for child in rows(
            db,
            "SELECT id FROM tasks WHERE parent_task_id=? "
            "AND state NOT IN ('succeeded','failed','cancelled','interrupted')",
            (task["id"],),
        ):
            request_task_cancellation(db, owner, child["id"])
    return {
        "memberId": member["id"],
        "workId": work["id"],
        "taskId": task["id"],
        "revision": task["revision"],
        "operationId": operation,
        "action": "steered",
    }


def mark_member_inbox_delivered(db, post_id, member_id):
    db.execute(
        "UPDATE swarm_inbox SET read_ms=COALESCE(read_ms,?) WHERE post_id=? AND member_id=?",
        (now_ms(), post_id, member_id),
    )


def drain_member_inbox_in_transaction(db, task_id):
    from roami_agent.storage.swarm_state_machine import mark_handoffs_read
    from roami_agent.storage.swarm_work_pause import active_pause, task_paused
    from roami_agent.storage.task_session_closures import session_closure

    task = row(db, "SELECT * FROM tasks WHERE id=?", (task_id,))
    if not task or task["state"] not in {"succeeded", "waiting_user"}:
        return False
    member = row(
        db,
        "SELECT m.*,w.id AS work_id,w.execution_generation AS work_generation "
        "FROM swarm_work_items w "
        "JOIN swarm_members m ON m.current_work_id=w.id AND m.swarm_id=w.swarm_id "
        "WHERE w.task_id=?",
        (task_id,),
    )
    if (
        not member
        or member["retired_ms"] is not None
        or member["intake_paused"]
        or member["work_generation"] != member["execution_generation"]
    ):
        return False
    team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (member["swarm_id"],))
    if (
        not team
        or team["owner_id"] != task["owner_id"]
        or team["archived"]
        or team["paused"]
        or active_pause(db, team["id"])
        or task_paused(db, task)
    ):
        return False
    closure = session_closure(db, task_id)
    if closure and closure["state"] in {"closing", "closed", "unknown"}:
        return False
    items = rows(
        db,
        "SELECT i.id,i.post_id AS postId,p.author,p.text,"
        "CASE WHEN p.private_member_id IS NOT NULL THEN 'member' ELSE 'group' END AS audience "
        "FROM swarm_inbox i JOIN swarm_posts p ON p.id=i.post_id "
        "LEFT JOIN swarm_post_routes r ON r.post_id=i.post_id "
        "WHERE i.member_id=? AND p.swarm_id=? "
        "AND i.read_ms IS NULL AND i.handled_post_id IS NULL "
        "AND COALESCE(r.author_member_id,'')!=i.member_id "
        "ORDER BY i.id ASC LIMIT 20",
        (member["id"], team["id"]),
    )
    if not items:
        return False
    inbox_ids = [item["id"] for item in items]
    digest = hashlib.sha256(encoded(inbox_ids).encode()).hexdigest()
    steer_key = f"swarm.inbox.drain:{team['id']}:{member['id']}:{digest}"
    dedupe = "task.steer:" + team["owner_id"] + ":" + steer_key
    if row(db, "SELECT id FROM jobs WHERE dedupe_key=?", (dedupe,)):
        mark_handoffs_read(db, inbox_ids, now_ms())
        return False
    if len(items) == 1:
        only = items[0]
        summary = format_swarm_chat_message(
            only["author"], only["text"], private=only["audience"] == "member"
        )
    else:
        lines = [
            f"- {'私信' if item['audience'] == 'member' else '群聊'} · "
            f"{chat_sender_label(item['author'])}：{item['text']}"
            for item in items
        ]
        summary = (
            "你刚才收到以下未读消息：\n"
            + "\n".join(lines)
            + '\n\n（群里回复用 `roami swarm say "回复内容"`，私信他人用 `roami swarm say --to 对方名 "私信内容"`）'
        )
    private = any(item["audience"] == "member" for item in items)
    action = wake_member_for_message(
        db,
        team["owner_id"],
        team,
        member["id"],
        summary,
        steer_key,
        interrupt_active=False,
        private=private,
    )
    if action["action"] == "steered":
        mark_handoffs_read(db, inbox_ids, now_ms())
        return True
    return False


class SwarmPlanDeliveryMixin:
    _latest_broadcast = staticmethod(latest_broadcast)
    _ensure_team_origin = staticmethod(ensure_team_origin)
    _assign_member_work_in_transaction = staticmethod(assign_member_work_in_transaction)
    _chat_sender_label = staticmethod(chat_sender_label)
    _format_swarm_chat_message = staticmethod(format_swarm_chat_message)
    _wake_member_for_message = staticmethod(wake_member_for_message)
    _mark_member_inbox_delivered = staticmethod(mark_member_inbox_delivered)
    drain_member_inbox_in_transaction = staticmethod(drain_member_inbox_in_transaction)

    def _deliver_chat_targets(
        self,
        db,
        owner,
        sid,
        spec,
        targets,
        *,
        include_main=False,
        private=False,
        detach_closed_task=False,
        broadcast_out=None,
    ):
        from roami_agent.storage.swarm_inbox import record_post
        from roami_agent.storage.swarm_work_pause import active_pause

        text = spec.get("text", "").strip()
        if not text or len(text) > 8000:
            raise DomainError("INVALID_SWARM_MESSAGE")

        def apply():
            team = group(db, owner, sid)
            if team["archived"]:
                raise DomainError("SWARM_ARCHIVED", 409)
            require_scope(team)
            member_ids = []
            for entry in targets:
                member = entry["member"]
                if not member:
                    raise DomainError("SWARM_MEMBER_TASK_REQUIRED", 409)
                stored = row(
                    db,
                    "SELECT id,retired_ms,intake_paused,current_work_id FROM swarm_members WHERE swarm_id=? AND id=?",
                    (sid, member["id"]),
                )
                if not stored:
                    raise DomainError("SWARM_MEMBER_NOT_FOUND", 404)
                if stored["retired_ms"] is not None:
                    raise DomainError("SWARM_MEMBER_RETIRED", 409)
                if stored["intake_paused"]:
                    raise DomainError("SWARM_MEMBER_INTAKE_PAUSED", 409)
                if stored["id"] not in member_ids:
                    member_ids.append(stored["id"])
            if len(member_ids) == 1 and not include_main and active_pause(db, sid):
                only_member = row(
                    db,
                    "SELECT current_work_id FROM swarm_members WHERE swarm_id=? AND id=?",
                    (sid, member_ids[0]),
                )
                work_row = (
                    row(
                        db,
                        "SELECT task_id FROM swarm_work_items WHERE id=? AND swarm_id=?",
                        (only_member["current_work_id"], sid),
                    )
                    if only_member and only_member["current_work_id"]
                    else None
                )
                if not work_row or not work_row["task_id"] or detach_closed_task:
                    raise DomainError("SWARM_WORK_PAUSED", 409)
            delivery_key = (
                "swarm.message:"
                + hashlib.sha256(encoded([sid, spec["commandKey"]]).encode()).hexdigest()
            )
            formatted = format_swarm_chat_message("human", text, private=private)
            recipients = []
            for member_id in member_ids:
                wake = wake_member_for_message(
                    db,
                    owner,
                    team,
                    member_id,
                    formatted,
                    f"{delivery_key}:target:{member_id}",
                    interrupt_active=True,
                    private=private,
                )
                recipients.append(wake)
            post_spec = dict(spec)
            if member_ids:
                post_spec["recipientMemberId"] = member_ids[0]
            if private and recipients and recipients[0].get("workId"):
                post_spec["workId"] = recipients[0]["workId"]
                if recipients[0]["action"] == "assigned":
                    post_spec["taskRevision"] = 1
            posted, _ = record_post(db, team, post_spec, "human", None, None, delivery_key)
            post_id = posted["id"]
            if not private:
                for wake in recipients:
                    db.execute(
                        "INSERT INTO swarm_inbox(post_id,main_conversation_id,member_id,created_ms) "
                        "SELECT id,NULL,?,created_ms FROM swarm_posts WHERE id=? ON CONFLICT DO NOTHING",
                        (wake["memberId"], post_id),
                    )
                    if wake["action"] in {"assigned", "steered"}:
                        mark_member_inbox_delivered(db, post_id, wake["memberId"])
            main_turn_id = None
            if include_main and not private:
                db.execute(
                    "INSERT INTO swarm_inbox(post_id,main_conversation_id,member_id,created_ms) "
                    "SELECT id,?,NULL,created_ms FROM swarm_posts WHERE id=? ON CONFLICT DO NOTHING",
                    (team["conversation_id"], post_id),
                )
                accepted = self.conversations.accept_in_transaction(
                    db, owner, team["conversation_id"], delivery_key + ":main", text
                )
                main_turn_id = accepted.get("turnId")
            single = len(recipients) == 1 and not include_main
            delivery = {
                "kind": recipients[0]["action"] if single else "multicast",
                "postId": post_id,
                "recipients": recipients,
                **({"memberId": recipients[0]["memberId"]} if single else {}),
                **({"workId": recipients[0]["workId"]} if single else {}),
                **(
                    {"taskId": recipients[0]["taskId"]}
                    if single and recipients[0].get("taskId")
                    else {}
                ),
                **(
                    {"revision": recipients[0]["revision"]}
                    if single and recipients[0].get("revision") is not None
                    else {}
                ),
                **({"taskRevision": 1} if single and recipients[0]["action"] == "assigned" else {}),
                **({"turnId": main_turn_id} if main_turn_id else {}),
            }
            db.execute(
                "UPDATE swarm_posts SET delivery_json=?,turn_id=? WHERE id=?",
                (encoded(delivery), main_turn_id, post_id),
            )
            if any(item["action"] == "assigned" for item in recipients):
                db.execute("UPDATE swarm_groups SET revision=revision+1 WHERE id=?", (sid,))
                team["revision"] += 1
            if not private:
                _changed(db, team, "swarm.message_delivered")
                if broadcast_out is not None:
                    broadcast_out.append(latest_broadcast(db, team, post_id))
            else:
                _changed(db, team, "swarm.plan_changed")
            return delivery

        return receipt(db, owner, spec["commandKey"], {"swarmId": sid, **spec}, apply, swarm_id=sid)
