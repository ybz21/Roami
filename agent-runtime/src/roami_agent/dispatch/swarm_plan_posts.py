"""Board posts, private message targeting, transactional posting, and inbox reads."""

import hashlib

from roami_agent.dispatch.swarm_plan_delivery import (
    format_swarm_chat_message,
    latest_broadcast,
    mark_member_inbox_delivered,
    wake_member_for_message,
)
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_repository import group, receipt
from roami_agent.storage.swarm_state_machine import (
    mentioned_targets_for_post,
    project_post_handoffs,
)


def _changed(*args, **kwargs):
    from roami_agent.dispatch import swarm_plans

    return swarm_plans.changed(*args, **kwargs)


def resolve_private_target(db, value, spec, actor, binding):
    explicit_id = spec.get("recipientMemberId")
    raw_target = spec.get("recipient")
    if explicit_id:
        target = row(
            db,
            "SELECT * FROM swarm_members WHERE swarm_id=? AND id=?",
            (value["id"], explicit_id),
        )
        if not target:
            raise DomainError("SWARM_MEMBER_NOT_FOUND", 404)
        kind = "member"
    elif isinstance(raw_target, str) and raw_target.strip():
        cleaned = raw_target.strip().lstrip("@").strip()
        if not cleaned:
            raise DomainError("INVALID_SWARM_MESSAGE")
        if cleaned.casefold() in {"main", "leader"}:
            if not binding.get("taskId"):
                raise DomainError("INVALID_SWARM_MESSAGE")
            return {"kind": "main"}
        target = row(
            db,
            "SELECT * FROM swarm_members WHERE swarm_id=? AND id=?",
            (value["id"], cleaned),
        )
        if not target:
            members = rows(
                db,
                "SELECT * FROM swarm_members WHERE swarm_id=? AND retired_ms IS NULL ORDER BY rowid",
                (value["id"],),
            )
            target = next((m for m in members if m["name"] == cleaned), None) or next(
                (m for m in members if m["name"].casefold() == cleaned.casefold()), None
            )
        if not target:
            raise DomainError("SWARM_MEMBER_NOT_FOUND", 404)
        kind = "member"
    else:
        raise DomainError("INVALID_SWARM_MESSAGE")
    if actor and target["id"] == actor["id"]:
        raise DomainError("INVALID_SWARM_MESSAGE")
    if target["retired_ms"] is not None:
        raise DomainError("SWARM_MEMBER_RETIRED", 409)
    if target["intake_paused"]:
        raise DomainError("SWARM_MEMBER_INTAKE_PAUSED", 409)
    return {"kind": kind, "member": target}


def post_in_transaction(
    db,
    owner,
    sid,
    spec,
    *,
    binding=None,
    require_current=False,
    wake_mentions=True,
    broadcast_out=None,
    wake_out=None,
    receipt_spec=None,
    conversations=None,
):
    if binding is not None and (not isinstance(binding, dict) or not binding):
        raise DomainError("SWARM_MAIN_REQUIRED", 403)
    text = spec.get("text", "").strip()
    if not text or len(text) > 8000:
        raise DomainError("INVALID_SWARM_MESSAGE")
    private = spec.get("audience") == "member"
    if "audience" in spec and (
        not private
        or spec.get("replyTo") is not None
        or (binding is None and not spec.get("recipientMemberId"))
        or (binding is not None and not (spec.get("recipientMemberId") or spec.get("recipient")))
    ):
        raise DomainError("INVALID_SWARM_MESSAGE")
    if type(spec.get("yieldToMain", False)) is not bool:
        raise DomainError("INVALID_SWARM_MESSAGE")
    if spec.get("yieldToMain") and (
        not binding
        or not binding.get("taskId")
        or private
        or spec.get("kind") not in {"question", "blocker"}
    ):
        raise DomainError("SWARM_MEMBER_REQUIRED", 403)
    identity_binding = (
        {
            key: binding[key]
            for key in ("conversation", "taskId", "runId", "taskRevision")
            if key in binding
        }
        if binding
        else None
    )

    from roami_agent.dispatch.swarm_message_binding import bound_member
    from roami_agent.storage.swarm_inbox import member_post_command_key, record_post

    current_actor = (
        bound_member(db, group(db, owner, sid), binding, active_run=True)
        if require_current
        else None
    )
    command_key = member_post_command_key(db, owner, sid, spec["commandKey"], identity_binding)

    def project_post(value, post_id):
        if project_post_handoffs(db, value, post_id):
            from roami_agent.storage.swarm_inbox_wakeup import queue_post

            return queue_post(db, value, post_id)
        return None

    applied = False

    def apply():
        nonlocal applied
        applied = True
        from roami_agent.storage.swarm_members import require_task_member_intake

        value = group(db, owner, sid)
        if value["archived"]:
            raise DomainError("SWARM_ARCHIVED", 409)
        actor = current_actor
        if binding is not None and not require_current:
            actor = bound_member(db, value, binding)
        author = "human"
        task_id = None
        if spec.get("workId"):
            target = row(
                db,
                "SELECT task_id FROM swarm_work_items WHERE swarm_id=? AND id=?",
                (sid, spec["workId"]),
            )
            if not target or not target["task_id"]:
                raise DomainError("SWARM_MEMBER_TASK_REQUIRED", 409)
            task_id = target["task_id"]
            if private:
                from roami_agent.storage.swarm_member_messages import require_recipient

                require_recipient(db, value, spec, task_id)
            require_task_member_intake(db, task_id)
            revision = spec.get("taskRevision")
            if type(revision) is not int or revision < 1:
                raise DomainError("TASK_REVISION_REQUIRED", 409)
            current = row(db, "SELECT revision FROM tasks WHERE id=?", (task_id,))
            if not current or current["revision"] != revision:
                raise DomainError("TASK_REVISION_CHANGED", 409)
        if binding is not None:
            if binding.get("taskId"):
                if spec.get("workId"):
                    raise DomainError("SWARM_MAIN_REQUIRED", 403)
                task_id = binding["taskId"]
                author = actor["name"]
            else:
                author = "main"
        delivery_key = (
            "swarm.message:" + hashlib.sha256(encoded([sid, command_key]).encode()).hexdigest()
        )
        dm_target = None
        resolved_spec = spec
        if private and binding is not None:
            dm_target = resolve_private_target(db, value, spec, actor, binding)
            resolved_spec = dict(spec)
            if dm_target["kind"] == "member":
                resolved_spec["recipientMemberId"] = dm_target["member"]["id"]
                resolved_spec.pop("recipient", None)
            else:
                resolved_spec["recipient"] = "main"
                resolved_spec.pop("recipientMemberId", None)
        result, created = record_post(
            db, value, resolved_spec, author, task_id, binding, delivery_key
        )
        if private and binding is not None and created:
            if dm_target["kind"] == "member":
                target_member = dm_target["member"]
                db.execute(
                    "INSERT INTO swarm_inbox(post_id,main_conversation_id,member_id,created_ms) "
                    "SELECT id,NULL,?,created_ms FROM swarm_posts WHERE id=? ON CONFLICT DO NOTHING",
                    (target_member["id"], result["id"]),
                )
                action = wake_member_for_message(
                    db,
                    owner,
                    value,
                    target_member["id"],
                    format_swarm_chat_message(author, text, private=True),
                    f"{delivery_key}:dm:{target_member['id']}",
                    interrupt_active=False,
                    private=True,
                )
                if action["action"] in {"assigned", "steered"}:
                    mark_member_inbox_delivered(db, result["id"], target_member["id"])
                delivery = {
                    "kind": "member_dm",
                    "author": author,
                    "authorMemberId": actor["id"] if actor else None,
                    "recipientMemberId": target_member["id"],
                    "recipientName": target_member["name"],
                    "action": action["action"],
                    "workId": action.get("workId"),
                    "taskId": action.get("taskId"),
                }
                db.execute(
                    "UPDATE swarm_posts SET delivery_json=? WHERE id=?",
                    (encoded(delivery), result["id"]),
                )
                if action["action"] == "assigned":
                    db.execute("UPDATE swarm_groups SET revision=revision+1 WHERE id=?", (sid,))
                    value["revision"] += 1
                if action["action"] in {"assigned", "steered"} and wake_out is not None:
                    wake_out.append(target_member["id"])
                result["audience"] = "member"
                result["recipientMemberId"] = target_member["id"]
                result["recipientName"] = target_member["name"]
                _changed(db, value, "swarm.private_message")
            else:
                db.execute(
                    "INSERT INTO swarm_inbox(post_id,main_conversation_id,member_id,created_ms) "
                    "SELECT id,?,NULL,created_ms FROM swarm_posts WHERE id=? ON CONFLICT DO NOTHING",
                    (value["conversation_id"], result["id"]),
                )
                from roami_agent.storage.swarm_inbox_wakeup import queue_post

                queued_job = queue_post(db, value, result["id"])
                main_turn_id = None
                if not queued_job and conversations is not None and not value["paused"]:
                    try:
                        accepted = conversations.accept_in_transaction(
                            db,
                            owner,
                            value["conversation_id"],
                            f"{delivery_key}:dm:main",
                            f"[私信 来自 {author}] {text}",
                        )
                        main_turn_id = accepted.get("turnId")
                        if wake_out is not None:
                            wake_out.append("main")
                    except DomainError:
                        pass
                elif queued_job and wake_out is not None:
                    wake_out.append("main")
                delivery = {
                    "kind": "member_dm",
                    "author": author,
                    "authorMemberId": actor["id"] if actor else None,
                    "recipientMemberId": "main",
                    "recipientName": "main",
                    **({"turnId": main_turn_id} if main_turn_id else {}),
                }
                db.execute(
                    "UPDATE swarm_posts SET delivery_json=? WHERE id=?",
                    (encoded(delivery), result["id"]),
                )
                result["audience"] = "member"
                result["recipientMemberId"] = "main"
                result["recipientName"] = "main"
                _changed(db, value, "swarm.private_message")
        if not private:
            queued_main_job = project_post(value, result["id"])
            if wake_mentions and created and binding is not None:
                mentioned = mentioned_targets_for_post(db, value, result["id"])
                assigned_any = False
                for target_member_id in mentioned["members"]:
                    action = wake_member_for_message(
                        db,
                        owner,
                        value,
                        target_member_id,
                        format_swarm_chat_message(author, text, private=False),
                        f"{delivery_key}:mention:{target_member_id}",
                        interrupt_active=False,
                    )
                    if action["action"] in {"assigned", "steered"}:
                        mark_member_inbox_delivered(db, result["id"], target_member_id)
                    if action["action"] == "assigned":
                        assigned_any = True
                    if action["action"] in {"assigned", "steered"} and wake_out is not None:
                        wake_out.append(target_member_id)
                if assigned_any:
                    db.execute("UPDATE swarm_groups SET revision=revision+1 WHERE id=?", (sid,))
                    value["revision"] += 1
                if mentioned["main"] and author != "main":
                    if queued_main_job and wake_out is not None:
                        wake_out.append("main")
                    elif not queued_main_job and conversations is not None and not value["paused"]:
                        try:
                            conversations.accept_in_transaction(
                                db,
                                owner,
                                value["conversation_id"],
                                f"{delivery_key}:mention:main",
                                f"[群聊 {author} 提及你] {text}",
                            )
                            if wake_out is not None:
                                wake_out.append("main")
                        except DomainError:
                            pass
        if spec.get("yieldToMain"):
            from roami_agent.storage.swarm_member_yield import request

            result.update(request(db, value, binding, spec, result["id"], command_key=command_key))
        if created and not private:
            _changed(db, value, "swarm.message")
            if broadcast_out is not None:
                broadcast_out.append(latest_broadcast(db, value, result["id"]))
        return result

    result = receipt(
        db,
        owner,
        command_key,
        {
            "swarmId": sid,
            **(receipt_spec if receipt_spec is not None else spec),
            "binding": identity_binding,
        },
        apply,
        swarm_id=sid,
    )
    if not applied and not private:
        project_post(group(db, owner, sid), result["id"])
    return result


class SwarmPlanPostsMixin:
    _resolve_private_target = staticmethod(resolve_private_target)
    post_in_transaction = staticmethod(post_in_transaction)

    async def post(self, owner, sid, spec, *, binding=None, require_current=False):
        broadcast = []
        woke = []
        result = await self.db.call(
            lambda db: self.post_in_transaction(
                db,
                owner,
                sid,
                spec,
                binding=binding,
                require_current=require_current,
                broadcast_out=broadcast,
                wake_out=woke,
                conversations=self.conversations,
            ),
            write=True,
        )
        if broadcast:
            self._emit_message(owner, sid, broadcast[-1])
        if woke:
            self.wakeup.set()
        return result

    async def inbox(self, owner, sid, spec, *, binding=None, require_current=False):
        from roami_agent.dispatch.swarm_message_binding import bound_member
        from roami_agent.storage.swarm_inbox import inbox

        def read(db):
            value = group(db, owner, sid)
            member_id = spec.get("memberId")
            if binding is not None:
                actor = bound_member(db, value, binding, active_run=require_current)
                member_id = actor["id"] if actor else None
                if spec.get("memberId") not in (None, member_id):
                    raise DomainError("SWARM_MEMBER_REQUIRED", 403)
            before_changes = db.total_changes
            result = inbox(
                db,
                value,
                member_id=member_id,
                limit=spec.get("limit", 20),
                before=spec.get("before"),
                mark_read=binding is not None,
            )
            if db.total_changes > before_changes:
                _changed(db, value, "swarm.inbox.read")
            return result

        return await self.db.call(read, write=binding is not None)
