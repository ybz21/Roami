"""Plan work advancement, crash recovery, and top-level message dispatch."""

import hashlib
import json

from roami_agent.conversation.service import is_slash_command
from roami_agent.dispatch.swarm_plan_delivery import is_dead_or_unstarted_failure
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_memory import page_memory
from roami_agent.storage.swarm_repository import enqueue, group
from roami_agent.storage.swarm_scopes import require_scope
from roami_agent.storage.swarm_state_machine import reconcile_rounds


def _changed(*args, **kwargs):
    from roami_agent.dispatch import swarm_plans

    return swarm_plans.changed(*args, **kwargs)


class SwarmPlanExecutionMixin:
    async def advance(self, job):
        sid = job["aggregate_id"]
        async with self.lock(sid):

            def admit(db):
                saved = row(db, "SELECT state FROM jobs WHERE id=?", (job["id"],))
                if saved and saved["state"] != "queued":
                    return None
                if row(
                    db,
                    "SELECT 1 FROM jobs WHERE kind='swarm.advance' AND aggregate_id=? AND state='running'",
                    (sid,),
                ):
                    return None
                if saved:
                    db.execute("UPDATE jobs SET state='running' WHERE id=?", (job["id"],))
                team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (sid,))
                if not team or team["paused"] or team["archived"]:
                    return team, []
                try:
                    require_scope(group(db, team["owner_id"], sid))
                except DomainError as exc:
                    pending = db.execute(
                        "UPDATE swarm_work_items SET dispatch_error=? WHERE swarm_id=? AND task_id IS NULL AND dispatch_error IS NULL",
                        (exc.code, sid),
                    )
                    if pending.rowcount:
                        _changed(db, team)
                    return team, []
                if not team["origin_message_id"]:
                    return team, []
                stale_tasks = rows(
                    db,
                    "SELECT DISTINCT downstream.task_id,active.revision FROM swarm_work_items downstream "
                    "JOIN tasks active ON active.id=downstream.task_id "
                    "JOIN swarm_dependencies d ON d.work_id=downstream.id "
                    "JOIN swarm_work_items upstream ON upstream.id=d.upstream_id JOIN tasks t ON t.id=upstream.task_id "
                    "WHERE downstream.swarm_id=? AND active.state IN ('preparing','running','queued') "
                    "AND t.revision!=d.task_revision",
                    (sid,),
                )
                for stale in stale_tasks:
                    self.tasks.cancel_in_transaction(
                        db, team["owner_id"], stale["task_id"], expected_revision=stale["revision"]
                    )
                items = rows(
                    db,
                    "SELECT * FROM swarm_work_items WHERE swarm_id=? AND task_id IS NULL AND dispatch_error IS NULL ORDER BY rowid",
                    (sid,),
                )
                return team, items

            admitted = await self.db.call(admit, write=True)
            if admitted is None:
                return
            info, items = admitted
            if items:
                target = json.loads(info["target_json"])
                if target["kind"] == "project":
                    target.pop("directory", None)
                for item in items:
                    inputs = await self.db.call(
                        lambda db, item=item: self.dispatch_inputs(db, info["owner_id"], sid, item)
                    )
                    if inputs is None:
                        continue
                    origin_id, _, evidence, member_identity, provider = inputs
                    tool_hint = (
                        "Read pending messages with swarm_inbox_read, read group chat with swarm_chat_read, and share progress, deliverables, or @teammate collaboration via swarm_post."
                        if item["executor"] == "native"
                        else 'Read unread group/private messages with `roami swarm inbox`. Post updates or `@teammate` in group chat with `roami swarm say "..."`, or send a direct private message to a teammate/Main with `roami swarm say --to <teammate|main> "..."`.'
                    )
                    goal = (
                        item["goal"]
                        + "\n\nAutonomous group member ("
                        + item["member_name"]
                        + " in swarm "
                        + sid
                        + "): "
                        + tool_hint
                    )
                    if item["acceptance"]:
                        goal += "\nAcceptance criteria:\n" + item["acceptance"]
                    if member_identity:
                        goal += (
                            "\nMember memory: members/"
                            + member_identity["id"]
                            + "/memory.md (reference context)."
                        )
                    if item["deliverables_json"] and item["deliverables_json"] != "[]":
                        goal += "\nDeclared deliverables:\n" + item["deliverables_json"]
                    memory = page_memory(await self.memory_read(info["owner_id"], sid), sid)
                    if memory.get("content") or memory.get("source"):
                        goal += "\nShared team memory (reference knowledge):\n" + encoded(memory)
                    if evidence:
                        goal += "\nVerified upstream results:\n" + encoded(evidence)

                    def check_inputs(db, item=item, inputs=inputs):
                        if self.dispatch_inputs(db, info["owner_id"], sid, item) != inputs:
                            raise DomainError("SWARM_DISPATCH_CHANGED", 409)

                    def resolve_instance(db, item=item):
                        check_inputs(db)
                        return self.native_instance_for_work(db, item)

                    def bind(db, task, item=item):
                        check_inputs(db)
                        db.execute(
                            "UPDATE swarm_work_items SET task_id=? WHERE id=?",
                            (task["id"], item["id"]),
                        )
                        db.execute(
                            "UPDATE swarm_posts SET task_id=? WHERE swarm_id=? "
                            "AND private_work_id=? AND task_id IS NULL",
                            (task["id"], sid, item["id"]),
                        )
                        reconcile_rounds(db, task_id=task["id"])
                        _changed(db, info, "swarm.assigned")

                    task_target = (
                        {
                            "kind": "session",
                            "sessionId": provider["session_id"],
                            "providerLaunchKey": provider["launch_key"],
                            "projectId": target.get("projectId"),
                        }
                        if provider
                        else target
                    )
                    try:
                        await self.tasks.create(
                            info["owner_id"],
                            info["conversation_id"],
                            goal,
                            key="swarm.work:"
                            + item["id"]
                            + (
                                ":generation:" + str(item["execution_generation"])
                                if item["execution_generation"] > 1
                                else ""
                            ),
                            executor=item["executor"],
                            model=None if provider else item["model"],
                            target=task_target,
                            title=item["title"],
                            origin_message_id=origin_id,
                            resolve_member_instance=resolve_instance
                            if item["executor"] == "native"
                            else None,
                            bind_task=bind,
                        )
                    except DomainError as exc:
                        if exc.code == "SWARM_DISPATCH_CHANGED":
                            continue
                        if exc.status >= 500:
                            raise

                        def failed(db, item=item, code=exc.code, inputs=inputs):
                            if self.dispatch_inputs(db, info["owner_id"], sid, item) != inputs:
                                return
                            db.execute(
                                "UPDATE swarm_work_items SET dispatch_error=? WHERE id=?",
                                (code, item["id"]),
                            )
                            _changed(db, info)

                        await self.db.call(failed, write=True)
                        continue

            await self.db.call(
                lambda db: db.execute(
                    "UPDATE jobs SET state='done' WHERE id=? AND state='running'", (job["id"],)
                ),
                write=True,
            )
        self.wakeup.set()

    async def recover(self):
        def write(db):
            db.execute(
                "UPDATE jobs SET state='queued' WHERE kind='swarm.advance' AND state='running'"
            )
            for item in rows(db, "SELECT id FROM swarm_groups WHERE paused=0 AND archived=0"):
                enqueue(db, item["id"], identity())

        await self.db.call(write, write=True)

    async def send(self, owner, sid, spec):
        from roami_agent.storage.swarm_mentions import resolve_targets

        def routing_info(db):
            team = group(db, owner, sid)
            work = rows(
                db,
                "SELECT w.id,w.member_name,w.task_id,t.revision AS task_revision,t.state AS task_state "
                "FROM swarm_work_items w LEFT JOIN tasks t ON t.id=w.task_id "
                "WHERE w.swarm_id=? ORDER BY w.rowid",
                (sid,),
            )
            members = rows(
                db,
                "SELECT id,name,current_work_id AS workId,retired_ms AS retiredAtMs,intake_paused AS intakePaused "
                "FROM swarm_members WHERE swarm_id=? ORDER BY rowid",
                (sid,),
            )
            closed_tasks = {
                entry["task_id"]
                for entry in rows(
                    db,
                    "SELECT task_id FROM task_session_closures WHERE state IN ('closing','closed') "
                    "AND task_id IN (SELECT task_id FROM swarm_work_items WHERE swarm_id=? AND task_id IS NOT NULL)",
                    (sid,),
                )
            }
            dead_tasks = set()
            for entry in work:
                if entry["task_id"] and entry["task_state"] == "failed":
                    latest = row(
                        db,
                        "SELECT executor_kind,session_id,result_json FROM task_attempts "
                        "WHERE task_id=? AND task_revision=? ORDER BY attempt_no DESC LIMIT 1",
                        (entry["task_id"], entry["task_revision"]),
                    )
                    parsed = (
                        json.loads(latest["result_json"])
                        if latest and latest["result_json"]
                        else {}
                    )
                    if is_dead_or_unstarted_failure(entry["task_state"], latest, parsed):
                        dead_tasks.add(entry["task_id"])
            return {
                "archived": bool(team["archived"]),
                "mainConversationId": team["conversation_id"],
                "work": work,
                "members": members,
                "closedTasks": closed_tasks,
                "deadTasks": dead_tasks,
            }

        broadcast = []
        async with self.lock(sid):
            info = await self.db.call(routing_info)
            private = spec.get("audience") == "member"
            plan = resolve_targets(spec, info)
            key = (
                "swarm.message:"
                + hashlib.sha256(encoded([sid, spec["commandKey"]]).encode()).hexdigest()
            )

            def commit_message(
                db,
                write,
                *,
                post_spec,
                target_work_id=None,
                target_task_id=None,
                inbox_member_id=None,
            ):
                posted = self.post_in_transaction(
                    db, owner, sid, post_spec, wake_mentions=False, receipt_spec=spec
                )
                post_id = posted["id"]
                stored = row(
                    db,
                    "SELECT delivery_json,delivery_key,task_id FROM swarm_posts WHERE id=?",
                    (post_id,),
                )
                if stored["delivery_json"]:
                    return json.loads(stored["delivery_json"])
                if write is None:
                    raise DomainError("SWARM_MEMBER_TASK_REQUIRED", 409)
                if target_work_id and stored["task_id"] != target_task_id:
                    raise DomainError("TASK_REVISION_CHANGED", 409)
                result = write(db, stored["delivery_key"] or "swarm.message:" + spec["commandKey"])
                if not target_work_id:
                    result = {"kind": "message", **result}
                db.execute(
                    "UPDATE swarm_posts SET delivery_json=?,turn_id=? WHERE id=?",
                    (encoded(result), result.get("turnId"), post_id),
                )
                if inbox_member_id and not private:
                    db.execute(
                        "INSERT INTO swarm_inbox(post_id,main_conversation_id,member_id,created_ms,read_ms) "
                        "SELECT id,NULL,?,created_ms,created_ms FROM swarm_posts WHERE id=? ON CONFLICT DO NOTHING",
                        (inbox_member_id, post_id),
                    )
                if not private:
                    team = group(db, owner, sid)
                    _changed(db, team, "swarm.message_delivered")
                    broadcast.append(self._latest_broadcast(db, team, post_id))
                return result

            if plan["mode"] == "main":
                if not self.chat:
                    raise DomainError("AGENT_RUNTIME_UNAVAILABLE", 503)
                if is_slash_command(spec["text"]):
                    if info["archived"]:
                        raise DomainError("SWARM_ARCHIVED", 409)
                    await self.db.call(lambda db: require_scope(group(db, owner, sid)))
                result = await self.chat.submit(
                    owner,
                    info["mainConversationId"],
                    key,
                    spec["text"],
                    commit_message=lambda db, write: commit_message(db, write, post_spec=spec),
                )
            elif plan["mode"] == "members" and (
                len(plan["targets"]) > 1
                or plan["includeMain"]
                or (
                    not plan["targets"][0]["explicitWorkId"]
                    and plan["targets"][0]["explicitTaskRevision"] is None
                    and plan["targets"][0]["member"] is not None
                )
            ):
                result = await self.db.call(
                    lambda db: self._deliver_chat_targets(
                        db,
                        owner,
                        sid,
                        spec,
                        plan["targets"],
                        include_main=plan["includeMain"],
                        private=private,
                        broadcast_out=broadcast,
                    ),
                    write=True,
                )
            else:
                target = plan["targets"][0]
                member, work = target["member"], target["work"]
                explicit_work_id = target["explicitWorkId"]
                work_task_id = work["task_id"] if work else None
                session_closed = bool(work_task_id and work_task_id in info["closedTasks"])
                dead_task = bool(work_task_id and work_task_id in info["deadTasks"])
                detach_dead = session_closed or (
                    dead_task and not explicit_work_id and target["explicitTaskRevision"] is None
                )
                if work_task_id and detach_dead and not explicit_work_id and member:
                    work_task_id = None
                if work and work_task_id:
                    resolved_spec = dict(spec)
                    resolved_spec["workId"] = work["id"]
                    if member:
                        resolved_spec["recipientMemberId"] = member["id"]
                    resolved_rev = target["taskRevision"]
                    if type(resolved_rev) is not int or resolved_rev < 1:
                        raise DomainError("TASK_REVISION_REQUIRED", 409)
                    resolved_spec["taskRevision"] = resolved_rev
                    result = await self.tasks.revisions.request(
                        owner,
                        work_task_id,
                        resolved_spec["text"],
                        resolved_rev,
                        key,
                        commit_message=lambda db, write: commit_message(
                            db,
                            write,
                            post_spec=resolved_spec,
                            target_work_id=work["id"],
                            target_task_id=work_task_id,
                            inbox_member_id=member["id"] if member else None,
                        ),
                        private_member_id=member["id"] if (private and member) else None,
                        execution_text=self._format_swarm_chat_message(
                            "human", resolved_spec["text"], private=private
                        ),
                        prompt_mode="chat",
                    )
                elif member:

                    def replay_or_deliver(db):
                        if explicit_work_id and private:
                            prior = row(
                                db,
                                "SELECT p.delivery_json FROM swarm_commands c "
                                "JOIN swarm_posts p ON p.id=json_extract(c.receipt_json,'$.id') "
                                "WHERE c.owner_id=? AND c.scope_kind='swarm' AND c.scope_id=? "
                                "AND c.command_key=? AND p.swarm_id=?",
                                (owner, sid, spec["commandKey"], sid),
                            )
                            if prior and prior["delivery_json"]:
                                return json.loads(prior["delivery_json"])
                        return self._deliver_chat_targets(
                            db,
                            owner,
                            sid,
                            spec,
                            [target],
                            include_main=False,
                            private=private,
                            detach_closed_task=detach_dead,
                            broadcast_out=broadcast,
                        )

                    result = await self.db.call(replay_or_deliver, write=True)
                else:
                    if work and not work["task_id"] and not private:
                        raise DomainError("SWARM_MEMBER_TASK_REQUIRED", 409)
                    if session_closed:
                        raise DomainError("TASK_SESSION_CLOSED", 409)
                    raise DomainError("SWARM_MEMBER_TASK_REQUIRED", 409)
        if broadcast:
            self._emit_message(owner, sid, broadcast[-1])
        self.wakeup.set()
        return result
