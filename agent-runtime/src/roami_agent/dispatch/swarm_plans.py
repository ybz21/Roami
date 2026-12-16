"""Main-owned collaboration plans over revision-bound managed tasks."""

import asyncio
import hashlib
import json
import sqlite3
from weakref import WeakValueDictionary

from roami_agent.context.execution_brief import execution_prompt
from roami_agent.conversation.service import is_slash_command
from roami_agent.dispatch.swarm_work_control import work_pause_view
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.executor_kind import is_executor
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.context_admission import assert_context_admitted
from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_coordination_admission import for_turn
from roami_agent.storage.swarm_memory import page_memory
from roami_agent.storage.swarm_repository import (
    apply_current_work,
    changed,
    dependency_ready,
    enqueue,
    group,
    post_item,
    post_page,
    receipt,
    scope_view,
    snapshot,
    unavailable_current_work,
)
from roami_agent.storage.swarm_scopes import project_scope, require_scope
from roami_agent.storage.swarm_state_machine import (
    mentioned_targets_for_post,
    project_post_handoffs,
    reconcile_rounds,
)
from roami_agent.storage.transcript_repository import owned


class SwarmPlans:
    def __init__(
        self,
        database,
        tasks,
        conversations,
        wakeup,
        *,
        settings=None,
        open_leader=None,
        scope_provider=None,
        memory_backend=None,
        check_reserved_provider=None,
        coordinator_sessions=None,
        scope_roster=None,
        artifacts=None,
    ):
        self.db, self.tasks, self.conversations, self.wakeup = (
            database,
            tasks,
            conversations,
            wakeup,
        )
        self.settings = settings
        self.scope_provider = scope_provider
        self.open_leader = scope_provider.open if scope_provider else open_leader
        self.memory_backend = memory_backend
        self.check_reserved_provider = check_reserved_provider
        self.coordinator_sessions = coordinator_sessions
        self.scope_roster = scope_roster
        self.artifacts = artifacts
        self.chat = None
        self.locks = WeakValueDictionary()
        self._message_listeners = []

    def add_message_listener(self, listener):
        if listener not in self._message_listeners:
            self._message_listeners.append(listener)

    def _emit_message(self, owner, sid, payload):
        if not payload or not self._message_listeners:
            return
        sequence, post = payload
        if post is None:
            return
        for listener in list(self._message_listeners):
            listener(owner, sid, sequence, post)

    @staticmethod
    def _latest_broadcast(db, team, post_id):
        post = post_item(db, team["conversation_id"], team["id"], post_id)
        if not post:
            return None
        sequence = db.execute(
            "SELECT COALESCE(MAX(id),0) FROM events WHERE conversation_id=?",
            (team["conversation_id"],),
        ).fetchone()[0]
        return sequence, post

    def lock(self, swarm_id):
        return self.locks.setdefault(swarm_id, asyncio.Lock())

    async def create(self, owner, spec, *, binding=None):
        cid = spec.get("mainConversationId")
        target = spec.get("target") or {"kind": "new_session"}
        if not isinstance(target, dict) or target.get("kind") not in {"project", "new_session"}:
            raise DomainError("INVALID_TASK_TARGET")
        if target["kind"] == "project":
            if not isinstance(target.get("projectId"), str) or not target["projectId"].strip():
                raise DomainError("INVALID_TASK_TARGET")
            target = {key: value for key, value in target.items() if key != "directory"}
        name, goal = str(spec.get("name", "")).strip(), str(spec.get("goal", "")).strip()
        if not name or len(name) > 100 or not goal or len(goal) > 30000:
            raise DomainError("INVALID_SWARM")
        bound = binding is not None

        def origin(db):
            if not bound:
                return None
            if not isinstance(binding, dict):
                raise DomainError("TASK_REQUIRES_ORIGIN_MESSAGE", 409)
            source = row(
                db,
                "SELECT m.id,m.conversation_id FROM messages m JOIN turns t ON t.id=m.turn_id "
                "AND t.conversation_id=m.conversation_id JOIN conversations c ON c.id=m.conversation_id "
                "WHERE t.id=? AND t.trigger_kind='user' AND t.state IN ('queued','running') "
                "AND t.branch_id=c.active_branch_id AND m.role='user' AND c.owner_id=? "
                "AND c.deleted_ms IS NULL AND m.deleted_ms IS NULL AND m.status!='deleted' "
                "AND NOT EXISTS(SELECT 1 FROM context_omissions o WHERE o.owner_id=c.owner_id AND o.message_id=m.id) "
                "ORDER BY m.seq LIMIT 1",
                (binding.get("turnId"), owner),
            )
            if not source or any(
                value and value != source["conversation_id"]
                for value in (cid, binding.get("conversation"))
            ):
                raise DomainError("TASK_REQUIRES_ORIGIN_MESSAGE", 409)
            assert_context_admitted(
                db,
                {
                    "id": binding["turnId"],
                    "owner_id": owner,
                    "conversation_id": source["conversation_id"],
                },
            )
            return source

        if bound:
            source = await self.db.call(origin)
            cid = source["conversation_id"]
        if not cid:
            if target["kind"] == "project":
                if self.open_leader is None:
                    raise DomainError("SWARM_MAIN_REQUIRED", 409)
                cid = (await self.open_leader(owner, name, target))["id"]
            else:
                key = spec.get("commandKey")
                if not isinstance(key, str) or not key.strip() or len(key) > 200:
                    raise DomainError("INVALID_REQUEST_KEY")
                prior = await self.db.call(
                    lambda db: row(
                        db,
                        "SELECT json_extract(receipt_json,'$.mainConversationId') AS cid FROM swarm_commands "
                        "WHERE owner_id=? AND scope_kind='' AND scope_id='' AND command_key=?",
                        (owner, key),
                    )
                )
                if prior and prior["cid"]:
                    cid = prior["cid"]
                else:
                    cid = (
                        await self.conversations.create(
                            owner,
                            name,
                            request_key="swarm-main:" + hashlib.sha256(key.encode()).hexdigest(),
                            request_scope={"swarmTarget": target},
                        )
                    )["id"]
        payload = {**spec, "mainConversationId": cid, "target": target}

        def write(db):
            source = origin(db)
            if self.scope_provider:
                scope = self.scope_provider.resolve(db, owner, cid, target)
            else:
                project = project_scope(db, owner, cid, target)
                scope = ("project", project) if project else None

            def new():
                conversation = owned(db, owner, cid)
                if row(
                    db,
                    "SELECT id FROM native_sessions WHERE conversation_id=? UNION ALL SELECT id FROM swarm_member_instances WHERE conversation_id=?",
                    (cid, cid),
                ):
                    raise DomainError("SWARM_MAIN_REQUIRED", 409)
                sid = "sw-" + identity()
                db.execute(
                    "INSERT INTO swarm_groups(id,owner_id,name,conversation_id,goal,target_json,created_ms,updated_ms,scope_kind,scope_id,origin_message_id) VALUES(?,?,?,?,?,?,?,?,?,?,?)",
                    (
                        sid,
                        owner,
                        name,
                        cid,
                        goal,
                        encoded(target),
                        now_ms(),
                        now_ms(),
                        *(scope or (None, None)),
                        source["id"] if source else None,
                    ),
                )
                value = group(db, owner, sid)
                changed(db, value, "swarm.created")
                return {"id": sid, "mainConversationId": conversation["id"], "revision": 1}

            result = receipt(
                db,
                owner,
                spec["commandKey"],
                payload,
                new,
                scope=scope,
            )
            if source:
                db.execute(
                    "UPDATE swarm_groups SET origin_message_id=COALESCE(origin_message_id,?) WHERE id=?",
                    (source["id"], result["id"]),
                )
            if not bound and self.chat:
                kickoff = execution_prompt("swarm-kickoff.md").replace("{{SWARM_ID}}", result["id"])
                kickoff = goal + "\n\n" + kickoff
                start = self.conversations.accept_in_transaction(
                    db, owner, cid, "swarm.start:" + result["id"], kickoff
                )
                db.execute(
                    "UPDATE swarm_groups SET origin_message_id=COALESCE(origin_message_id,?) WHERE id=?",
                    (start["messageId"], result["id"]),
                )
                if not row(
                    db,
                    "SELECT id FROM swarm_posts WHERE swarm_id=? AND turn_id=?",
                    (result["id"], start["turnId"]),
                ):
                    db.execute(
                        "INSERT INTO swarm_posts(swarm_id,author,text,created_ms,turn_id) VALUES(?,'human',?,?,?)",
                        (result["id"], goal, now_ms(), start["turnId"]),
                    )
                enqueue(db, result["id"], identity())

            return result

        try:
            result = await self.db.call(write, write=True)
        except sqlite3.IntegrityError as exc:
            raise DomainError("SWARM_NAME_EXISTS", 409) from exc
        self.wakeup.set()
        return result

    async def list(self, owner):
        def read(db):
            ids = rows(
                db,
                "SELECT g.id FROM swarm_groups g JOIN conversations c ON c.id=g.conversation_id WHERE g.owner_id=? AND c.deleted_ms IS NULL ORDER BY g.updated_ms DESC",
                (owner,),
            )
            result = []
            for item in ids:
                value = snapshot(db, owner, item["id"], work_pause_view=work_pause_view)
                value["sessionIds"], value["sessionOwners"] = self.navigation_session_attribution(
                    db, owner, value
                )
                result.append(value)
            return result

        values = await self.db.call(read)
        scopes = {self.roster_scope(value) for value in values}
        scopes.discard(None)
        rosters = await asyncio.gather(*(self.read_scope_roster(scope) for scope in scopes))
        by_scope = dict(zip(scopes, rosters, strict=True))
        for value in values:
            self.apply_scope_roster(value, by_scope.get(self.roster_scope(value)))
        return values

    @staticmethod
    def roster_scope(value):
        if not value["archived"] and value["memberProtocol"] == 1:
            scope = value["scope"]
            if ident := scope.get("projectId") or scope.get("id"):
                return scope["kind"], ident
        return None

    async def read_scope_roster(self, scope):
        try:
            if self.scope_provider:
                return await self.scope_provider.roster(scope)
            if self.scope_roster and scope[0] == "project":
                return await self.scope_roster(scope[1])
        except (DomainError, OSError, TimeoutError):
            return False
        return None

    @staticmethod
    def apply_scope_roster(value, roster):
        if roster is False:
            unavailable_current_work(value)
        elif roster and roster["swarmId"] == value["id"] and roster["members"]:
            apply_current_work(value, roster["members"])

    def navigation_sessions(self, db, owner, value):
        session_ids, _ = self.navigation_session_attribution(db, owner, value)
        return session_ids

    def navigation_session_attribution(self, db, owner, value):
        sid = value["id"]
        member_names = {
            member["id"]: member["name"] for member in (*value["members"], *value["retiredMembers"])
        }
        owners = {}
        if self.coordinator_sessions:
            for session_id in self.coordinator_sessions(db, owner, value):
                owners[session_id] = {"role": "main"}
        for entry in rows(
            db,
            "SELECT member_id, session_id FROM swarm_member_provider_generations "
            "WHERE swarm_id=? AND owner_id=? AND session_id IS NOT NULL",
            (sid, owner),
        ):
            member_id = entry["member_id"]
            member_name = member_names.get(member_id)
            owners[entry["session_id"]] = {
                "role": "member",
                "memberId": member_id,
                **({"memberName": member_name} if member_name else {}),
            }
        for entry in rows(
            db,
            "SELECT a.session_id, w.member_name FROM task_attempts a "
            "JOIN tasks t ON t.id=a.task_id JOIN swarm_work_items w ON w.task_id=t.id "
            "WHERE w.swarm_id=? AND t.owner_id=? AND t.origin_conversation_id=? "
            "AND a.session_id IS NOT NULL",
            (sid, owner, value["mainConversationId"]),
        ):
            session_id = entry["session_id"]
            if session_id not in owners:
                member_name = entry["member_name"]
                owners[session_id] = {
                    "role": "member",
                    **({"memberName": member_name} if member_name else {}),
                }
        for member in (*value["members"], *value["retiredMembers"]):
            if native := (member.get("instance") or {}).get("nativeSessionId"):
                owners["roami:" + native] = {
                    "role": "member",
                    "memberId": member["id"],
                    "memberName": member["name"],
                }
        return sorted(owners), owners

    async def identity(self, owner, sid):
        def read(db):
            team = group(db, owner, sid)
            return {
                "mainConversationId": team["conversation_id"],
                "archived": bool(team["archived"]),
                "scope": scope_view(team),
            }

        return await self.db.call(read)

    async def snapshot(self, owner, sid, *, include_memory=True, include_roster=False):
        value = await self.db.call(
            lambda db: snapshot(db, owner, sid, work_pause_view=work_pause_view)
        )
        if include_roster and (scope := self.roster_scope(value)):
            self.apply_scope_roster(value, await self.read_scope_roster(scope))
        if include_memory:
            value["teamMemory"] = await self.memory_read(owner, sid)
        return value

    async def posts(self, owner, sid, *, before=None, after=None, limit=50, binding=None):
        from roami_agent.dispatch.swarm_message_binding import bound_member

        if before is not None and after is not None:
            raise DomainError("INVALID_SWARM_QUERY", 400)
        if (
            type(limit) is not int
            or not 1 <= limit <= 100
            or any(
                cursor is not None and (type(cursor) is not int or not 1 <= cursor <= 2**63 - 1)
                for cursor in (before, after)
            )
        ):
            raise DomainError("INVALID_SWARM_POST_PAGE")

        def read(db):
            team = group(db, owner, sid)
            if binding is not None:
                bound_member(db, team, binding)
            return post_page(db, team, before=before, after=after, limit=limit)

        return await self.db.call(read)

    async def register_members(self, owner, sid, spec):
        items = spec.get("members")
        if not isinstance(items, list) or not items or len(items) > 100:
            raise DomainError("INVALID_SWARM_MEMBERS")

        def write(db):
            def apply():
                value = group(db, owner, sid)
                self.mutable(value, spec)
                from roami_agent.storage.swarm_members import member_for_plan

                result = []
                for item in items:
                    if not isinstance(item, dict):
                        raise DomainError("INVALID_SWARM_MEMBER")
                    member = member_for_plan(
                        db,
                        value,
                        item.get("name"),
                        item.get("executor"),
                        item.get("duty"),
                        model=item.get("model"),
                    )
                    if member["duty"] != item["duty"].strip():
                        raise DomainError("SWARM_MEMBER_DUTY_CONFLICT", 409)
                    result.append(member)
                db.execute(
                    "UPDATE swarm_groups SET revision=revision+1,member_protocol=1 WHERE id=?",
                    (sid,),
                )
                value["revision"] += 1
                changed(db, value, "swarm.members_changed")
                return {"id": sid, "revision": value["revision"], "members": result}

            return receipt(
                db, owner, spec["commandKey"], {"swarmId": sid, **spec}, apply, swarm_id=sid
            )

        async with self.lock(sid):
            return await self.db.call(write, write=True)

    async def update_member(self, owner, sid, member_id, spec):
        from roami_agent.dispatch.swarm_member_config import update_member

        async with self.lock(sid):
            result = await self.db.call(
                lambda db: update_member(db, owner, sid, member_id, spec), write=True
            )
        if "executor" in spec or "model" in spec:
            self.wakeup.set()
        return result

    async def change_members(self, owner, sid, spec):
        from roami_agent.dispatch.swarm_member_lifecycle import change_members

        async with self.lock(sid):
            result = await self.db.call(lambda db: change_members(db, owner, sid, spec), write=True)
        if spec["action"] == "resume_intake" or (
            spec["action"] == "retire" and spec.get("removeFromDelegation")
        ):
            self.wakeup.set()
        return result

    async def migrate_execution(self, owner, sid, spec):
        from roami_agent.dispatch.swarm_execution_migration import migrate_members
        from roami_agent.dispatch.swarm_provider_generations import (
            PreparationRequired,
            prepared_members,
            prior_migration,
        )

        async with self.lock(sid):
            try:
                return await self.db.call(lambda db: prior_migration(db, owner, sid, spec))
            except PreparationRequired:
                pass
            value = await self.db.call(lambda db: group(db, owner, sid))
            self.mutable(value, spec)
            if not value["paused"]:
                raise DomainError("SWARM_MIGRATION_REQUIRES_PAUSE", 409)
            proofs = await prepared_members(self.db, self.settings, value, spec)
            return await self.db.call(
                lambda db: migrate_members(
                    db,
                    owner,
                    sid,
                    spec,
                    prepared=proofs,
                    check_reserved_provider=self.check_reserved_provider,
                ),
                write=True,
            )

    async def member(
        self, owner, sid, member_id, *, before=None, limit=20, include_private_requests=True
    ):
        if (
            type(limit) is not int
            or not 1 <= limit <= 50
            or before is not None
            and (type(before) is not int or before < 1)
        ):
            raise DomainError("INVALID_SWARM_MEMBER_PAGE")

        def read(db):
            team = group(db, owner, sid)
            reconcile_rounds(db, member_id=member_id, swarm_id=sid)
            info = snapshot(db, owner, sid, work_pause_view=work_pause_view)
            member = next(
                (
                    item
                    for item in info["members"] + info["retiredMembers"]
                    if item["id"] == member_id
                ),
                None,
            )
            if not member:
                raise DomainError("SWARM_MEMBER_NOT_FOUND", 404)
            member["duty"] = row(db, "SELECT duty FROM swarm_members WHERE id=?", (member_id,))[
                "duty"
            ]
            from roami_agent.storage.swarm_members import round_page

            return {
                "member": member,
                "rounds": round_page(
                    db,
                    team,
                    member_id,
                    before,
                    limit,
                    include_private_requests=include_private_requests,
                ),
            }

        result = await self.db.call(read, write=True)
        from roami_agent.storage.swarm_evidence import verify_round_receipts

        await verify_round_receipts(self.db, self.artifacts, owner, result["rounds"]["items"])
        return result

    async def member_messages(self, owner, sid, member_id, *, before=None, limit=50):
        from roami_agent.storage.swarm_member_messages import message_page

        return await self.db.call(
            lambda db: message_page(db, owner, sid, member_id, before=before, limit=limit)
        )

    async def memory_read(self, owner, sid, *, offset=None, limit=8000, expected_sha256=None):
        from roami_agent.storage.swarm_memory import read_memory

        memory = await read_memory(self, owner, sid)
        if expected_sha256 is not None and expected_sha256 != memory.get("sha256"):
            raise DomainError("SWARM_MEMORY_REVISION_CHANGED", 409)
        return page_memory(memory, sid, offset=offset, limit=limit)

    async def update_profile(self, owner, sid, spec):
        name = spec["name"].strip()
        if not name or len(name) > 100 or not spec["commandKey"].strip():
            raise DomainError("INVALID_SWARM")

        def write(db):
            def apply():
                team = group(db, owner, sid)
                self.mutable(team, spec)
                logo = spec.get("logo", team["logo"])
                if team["name"] != name or team["logo"] != logo:
                    try:
                        db.execute(
                            "UPDATE swarm_groups SET name=?,logo=?,revision=revision+1 WHERE id=?",
                            (name, logo, sid),
                        )
                    except sqlite3.IntegrityError as exc:
                        if "UNIQUE constraint failed" not in str(exc):
                            raise
                        raise DomainError("SWARM_NAME_EXISTS", 409) from exc
                    team["name"] = name
                    team["revision"] += 1
                    changed(db, team, "swarm.profile.changed")
                result = {"id": sid, "name": name, "revision": team["revision"]}
                if "logo" in spec:
                    result["logo"] = logo
                return result

            return receipt(
                db, owner, spec["commandKey"], {"swarmId": sid, **spec}, apply, swarm_id=sid
            )

        async with self.lock(sid):
            return await self.db.call(write, write=True)

    async def memory_write(self, owner, sid, spec):
        from roami_agent.storage.swarm_memory import write_memory

        async with self.lock(sid):
            return await write_memory(self, owner, sid, spec)

    async def context(self, turn):
        from roami_agent.storage.swarm_group_replies import sources

        batch = (
            await self.db.call(lambda db: for_turn(db, turn))
            if turn.get("native_team_main")
            else None
        )
        groups = (
            [{"id": batch["swarm_id"]}]
            if batch
            else await self.db.call(
                lambda db: rows(
                    db,
                    "SELECT DISTINCT g.id FROM swarm_groups g LEFT JOIN swarm_work_items w ON w.swarm_id=g.id "
                    "WHERE g.owner_id=? AND g.archived=0 AND (g.conversation_id=? OR w.task_id=?) "
                    "ORDER BY g.updated_ms DESC LIMIT 5",
                    (
                        turn["owner_id"],
                        turn["conversation_id"],
                        turn.get("taskId")
                        or (
                            row(
                                db,
                                "SELECT task_id FROM task_attempts WHERE id=?",
                                (turn.get("executionRunId"),),
                            )
                            or {}
                        ).get("task_id"),
                    ),
                )
            )
        )
        values = []
        group_posts = {
            post["swarm_id"]: post["id"]
            for post in await self.db.call(lambda db: sources(db, turn))
        }
        for value in groups:
            memory = page_memory(await self.memory_read(turn["owner_id"], value["id"]), value["id"])
            if batch and self.memory_backend is not None:
                memory = self.memory_backend.references(memory)
            sid = value["id"]
            values.append(
                {
                    "swarmId": sid,
                    "teamMemory": memory,
                    **({"groupChatPostId": group_posts[sid]} if sid in group_posts else {}),
                }
            )
        return values

    async def plan(self, owner, sid, spec):
        items = spec.get("items", [])
        if not isinstance(items, list) or not items or len(items) > 100:
            raise DomainError("INVALID_SWARM_PLAN")

        def write(db):
            def apply():
                value = group(db, owner, sid)
                self.mutable(value, spec)
                existing = rows(
                    db,
                    "SELECT w.*,m.retired_ms FROM swarm_work_items w "
                    "LEFT JOIN swarm_member_work b ON b.work_id=w.id "
                    "LEFT JOIN swarm_members m ON m.id=b.member_id WHERE w.swarm_id=?",
                    (sid,),
                )
                by_name = {item["member_name"]: item["id"] for item in existing}
                retired_names = {
                    item["member_name"] for item in existing if item["retired_ms"] is not None
                }
                reassignable = {
                    item["member_name"]: item
                    for item in existing
                    if item["task_id"] is None
                    and item["dispatch_error"]
                    in {"SWARM_MEMBER_REASSIGN_REQUIRED", "SWARM_MEMBER_RETIRED"}
                }
                seen_names = set()
                for item in items:
                    if (
                        not isinstance(item, dict)
                        or not isinstance(item.get("dependencies", []), list)
                        or any(not isinstance(dep, dict) for dep in item.get("dependencies", []))
                    ):
                        raise DomainError("INVALID_SWARM_PLAN")
                    if not all(
                        isinstance(item.get(key), str) and item[key].strip()
                        for key in ("member", "title", "goal", "acceptance")
                    ) or not is_executor(item.get("executor")):
                        raise DomainError("INVALID_SWARM_PLAN")
                    from roami_agent.storage.swarm_evidence import validate_deliverables

                    validate_deliverables(item.get("deliverables", []))
                    name = item["member"].strip()
                    if (
                        name.casefold() in {"leader", "main"}
                        or name in seen_names
                        or name in by_name
                        and name not in reassignable
                        or len(name) > 80
                        or len(item["title"]) > 80
                        or len(item["goal"]) > 30000
                        or len(item["acceptance"]) > 8000
                    ):
                        raise DomainError("INVALID_SWARM_MEMBER")
                    seen_names.add(name)
                    from roami_agent.storage.swarm_members import (
                        member_for_plan,
                        require_member_intake,
                    )

                    if value["member_protocol"] and not item.get("memberId"):
                        raise DomainError("SWARM_MEMBER_ID_REQUIRED", 409)
                    member = member_for_plan(
                        db, value, name, item["executor"], item["title"], item.get("memberId")
                    )
                    require_member_intake(member)
                    previous_work = reassignable.get(name)
                    if previous_work and previous_work["id"] == member["current_work_id"]:
                        ident = previous_work["id"]
                        by_name[name] = ident
                        db.execute("DELETE FROM swarm_dependencies WHERE work_id=?", (ident,))
                        db.execute(
                            "UPDATE swarm_work_items SET title=?,goal=?,acceptance=?,integration=?,deliverables_json=?,dispatch_error=NULL WHERE id=?",
                            (
                                item["title"],
                                item["goal"],
                                item["acceptance"],
                                int(item.get("integration") is True),
                                encoded(item.get("deliverables", [])),
                                ident,
                            ),
                        )
                        continue
                    if row(
                        db,
                        "SELECT work_id FROM swarm_member_work WHERE member_id=?",
                        (member["id"],),
                    ):
                        raise DomainError("INVALID_SWARM_MEMBER")
                    ident = identity()
                    by_name[name] = ident
                    db.execute(
                        "INSERT INTO swarm_work_items(id,swarm_id,member_name,executor,title,goal,acceptance,integration,deliverables_json) VALUES(?,?,?,?,?,?,?,?,?)",
                        (
                            ident,
                            sid,
                            name,
                            item["executor"],
                            item["title"],
                            item["goal"],
                            item["acceptance"],
                            int(item.get("integration") is True),
                            encoded(item.get("deliverables", [])),
                        ),
                    )
                    db.execute(
                        "UPDATE swarm_work_items SET model=?,execution_generation=? WHERE id=?",
                        (member["model"], member["execution_generation"], ident),
                    )
                    db.execute("INSERT INTO swarm_member_work VALUES(?,?)", (member["id"], ident))
                    db.execute(
                        "UPDATE swarm_members SET current_work_id=? WHERE id=?",
                        (ident, member["id"]),
                    )
                for item in items:
                    dependencies = list(item.get("dependencies", []))
                    if item.get("integration") is True:
                        known = {dep.get("member") for dep in dependencies}
                        dependencies.extend(
                            {
                                "member": name,
                                "revision": (
                                    row(
                                        db,
                                        "SELECT t.revision FROM tasks t JOIN swarm_work_items w ON w.task_id=t.id WHERE w.id=?",
                                        (by_name[name],),
                                    )
                                    or {}
                                ).get("revision", 1),
                            }
                            for name in by_name
                            if name != item["member"].strip()
                            and name not in known
                            and name not in retired_names
                        )
                    for dep in dependencies:
                        if not isinstance(dep.get("member"), str) or (
                            dep.get("artifactId") is not None
                            and not isinstance(dep["artifactId"], str)
                        ):
                            raise DomainError("INVALID_SWARM_DEPENDENCY")
                        upstream = by_name.get(dep.get("member"))
                        revision = dep.get("revision", 1)
                        if not upstream or type(revision) is not int or revision < 1:
                            raise DomainError("INVALID_SWARM_DEPENDENCY")
                        db.execute(
                            "INSERT INTO swarm_dependencies VALUES(?,?,?,?)",
                            (
                                by_name[item["member"].strip()],
                                upstream,
                                revision,
                                dep.get("artifactId"),
                            ),
                        )
                edges = rows(
                    db,
                    "SELECT d.work_id,d.upstream_id FROM swarm_dependencies d JOIN swarm_work_items w ON w.id=d.work_id WHERE w.swarm_id=?",
                    (sid,),
                )
                graph = {ident: [] for ident in by_name.values()}
                for edge in edges:
                    graph[edge["work_id"]].append(edge["upstream_id"])
                visiting, visited = set(), set()

                def visit(ident):
                    if ident in visiting:
                        raise DomainError("SWARM_DEPENDENCY_CYCLE", 409)
                    if ident in visited:
                        return
                    visiting.add(ident)
                    for upstream in graph[ident]:
                        visit(upstream)
                    visiting.remove(ident)
                    visited.add(ident)

                for ident in graph:
                    visit(ident)
                value["revision"] += 1
                db.execute(
                    "UPDATE swarm_groups SET revision=? WHERE id=?", (value["revision"], sid)
                )
                changed(db, value, "swarm.plan_changed")
                enqueue(db, sid, identity())
                return {"id": sid, "revision": value["revision"]}

            return receipt(
                db, owner, spec["commandKey"], {"swarmId": sid, **spec}, apply, swarm_id=sid
            )

        async with self.lock(sid):
            try:
                result = await self.db.call(write, write=True)
            except sqlite3.IntegrityError as exc:
                raise DomainError("INVALID_SWARM_DEPENDENCY", 409) from exc
        self.wakeup.set()
        return result

    @staticmethod
    def mutable(value, spec):
        if value["archived"]:
            raise DomainError("SWARM_ARCHIVED", 409)
        if spec.get("expectedRevision") != value["revision"]:
            raise DomainError("SWARM_PLAN_CHANGED", 409)

    async def control(self, owner, sid, spec):
        action = spec.get("action")
        if action in {"pause_work", "resume_work"}:
            from roami_agent.dispatch.swarm_work_control import control_work

            return await control_work(self, owner, sid, spec)
        if action not in {"pause", "resume", "archive", "stop"}:
            raise DomainError("INVALID_SWARM_ACTION")

        def write(db):
            def apply():
                value = group(db, owner, sid)
                self.mutable(value, spec)
                from roami_agent.storage.swarm_work_pause import active_pause

                if active_pause(db, sid):
                    raise DomainError("SWARM_WORK_ALREADY_PAUSED", 409)
                db.execute(
                    "UPDATE swarm_groups SET paused=?,archived=?,revision=revision+1 WHERE id=?",
                    (int(action != "resume"), int(action == "archive"), sid),
                )
                value["revision"] += 1
                changed(db, value)
                if action == "resume":
                    enqueue(db, sid, identity())
                targets = (
                    rows(
                        db,
                        "SELECT t.id AS taskId,t.revision FROM tasks t JOIN swarm_work_items w ON w.task_id=t.id WHERE w.swarm_id=?",
                        (sid,),
                    )
                    if action == "stop"
                    else []
                )
                return {
                    "id": sid,
                    "revision": value["revision"],
                    "action": action,
                    "targets": targets,
                }

            result = receipt(
                db, owner, spec["commandKey"], {"swarmId": sid, **spec}, apply, swarm_id=sid
            )
            if action == "stop":
                for item in result["targets"]:
                    current = row(db, "SELECT revision FROM tasks WHERE id=?", (item["taskId"],))
                    if current and current["revision"] == item["revision"]:
                        self.tasks.cancel_in_transaction(
                            db, owner, item["taskId"], expected_revision=item["revision"]
                        )
            return result

        async with self.lock(sid):
            result = await self.db.call(write, write=True)
        self.wakeup.set()
        return result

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

    @staticmethod
    def _resolve_private_target(db, value, spec, actor, binding):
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

    @staticmethod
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
            or (
                binding is not None and not (spec.get("recipientMemberId") or spec.get("recipient"))
            )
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
                dm_target = SwarmPlans._resolve_private_target(db, value, spec, actor, binding)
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
                    action = SwarmPlans._wake_member_for_message(
                        db,
                        owner,
                        value,
                        target_member["id"],
                        SwarmPlans._format_swarm_chat_message(author, text, private=True),
                        f"{delivery_key}:dm:{target_member['id']}",
                        interrupt_active=False,
                        private=True,
                    )
                    if action["action"] in {"assigned", "steered"}:
                        SwarmPlans._mark_member_inbox_delivered(
                            db, result["id"], target_member["id"]
                        )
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
                    changed(db, value, "swarm.private_message")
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
                    changed(db, value, "swarm.private_message")
            if not private:
                queued_main_job = project_post(value, result["id"])
                if wake_mentions and created and binding is not None:
                    mentioned = mentioned_targets_for_post(db, value, result["id"])
                    assigned_any = False
                    for target_member_id in mentioned["members"]:
                        action = SwarmPlans._wake_member_for_message(
                            db,
                            owner,
                            value,
                            target_member_id,
                            SwarmPlans._format_swarm_chat_message(author, text, private=False),
                            f"{delivery_key}:mention:{target_member_id}",
                            interrupt_active=False,
                        )
                        if action["action"] in {"assigned", "steered"}:
                            SwarmPlans._mark_member_inbox_delivered(
                                db, result["id"], target_member_id
                            )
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
                        elif (
                            not queued_main_job
                            and conversations is not None
                            and not value["paused"]
                        ):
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

                result.update(
                    request(db, value, binding, spec, result["id"], command_key=command_key)
                )
            if created and not private:
                changed(db, value, "swarm.message")
                if broadcast_out is not None:
                    broadcast_out.append(SwarmPlans._latest_broadcast(db, value, result["id"]))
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
                changed(db, value, "swarm.inbox.read")
            return result

        return await self.db.call(read, write=binding is not None)

    @staticmethod
    def dispatch_inputs(db, owner, sid, item):
        from roami_agent.storage.approval_gate import work_paused

        if work_paused(db, sid, item["id"]):
            return None
        from roami_agent.dispatch.swarm_provider_generations import provider_for_work

        team = group(db, owner, sid)
        require_scope(team)
        current = row(db, "SELECT * FROM swarm_work_items WHERE id=?", (item["id"],))
        if current != item or team["paused"] or team["archived"]:
            return None
        deps = rows(
            db,
            "SELECT * FROM swarm_dependencies WHERE work_id=? ORDER BY upstream_id",
            (item["id"],),
        )
        if not all(dependency_ready(db, dep) for dep in deps):
            return None
        evidence = [
            row(
                db,
                "SELECT w.title,w.task_id,t.revision,json_extract(a.result_json,'$.summary') AS summary "
                "FROM swarm_work_items w JOIN tasks t ON t.id=w.task_id JOIN task_attempts a "
                "ON a.task_id=t.id AND a.task_revision=t.revision WHERE w.id=? "
                "ORDER BY a.attempt_no DESC LIMIT 1",
                (dep["upstream_id"],),
            )
            for dep in deps
        ]
        if any(entry is None for entry in evidence):
            return None
        from roami_agent.storage.swarm_private_rounds import private_round

        for entry in evidence:
            if private_round(db, entry["task_id"], entry["revision"]):
                entry.pop("summary", None)
        member = row(
            db,
            "SELECT m.id,m.duty,m.intake_paused,m.retired_ms FROM swarm_members m JOIN swarm_member_work b ON b.member_id=m.id "
            "WHERE b.work_id=?",
            (item["id"],),
        )
        if member and (member["intake_paused"] or member["retired_ms"] is not None):
            return None
        return team["origin_message_id"], deps, evidence, member, provider_for_work(db, item["id"])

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
                        changed(db, team)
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
                        changed(db, info, "swarm.assigned")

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
                            changed(db, info)

                        await self.db.call(failed, write=True)
                        continue

            await self.db.call(
                lambda db: db.execute(
                    "UPDATE jobs SET state='done' WHERE id=? AND state='running'", (job["id"],)
                ),
                write=True,
            )
        self.wakeup.set()

    @staticmethod
    def native_instance_for_work(db, item):
        from roami_agent.storage.member_instances import ensure_native_instance

        member = row(
            db,
            "SELECT m.* FROM swarm_members m JOIN swarm_member_work b ON b.member_id=m.id WHERE b.work_id=?",
            (item["id"],),
        )
        if not member:
            raise DomainError("MEMBER_INSTANCE_BINDING_CONFLICT", 409)
        instance = ensure_native_instance(db, member)
        return instance["id"] if instance else None

    async def dependencies(self, owner, sid, spec):
        def write(db):
            def apply():
                value = group(db, owner, sid)
                self.mutable(value, spec)
                work = row(
                    db,
                    "SELECT * FROM swarm_work_items WHERE id=? AND swarm_id=?",
                    (spec["workId"], sid),
                )
                if not work:
                    raise DomainError("SWARM_MEMBER_TASK_REQUIRED", 404)
                if row(
                    db,
                    "SELECT 1 FROM swarm_members WHERE current_work_id=? AND retired_ms IS NOT NULL",
                    (work["id"],),
                ):
                    raise DomainError("SWARM_MEMBER_RETIRED", 409)
                if work["dispatch_error"] == "SWARM_MEMBER_RETIRED":
                    raise DomainError("SWARM_MEMBER_REASSIGN_REQUIRED", 409)
                if work["task_id"]:
                    task = row(
                        db, "SELECT state,revision FROM tasks WHERE id=?", (work["task_id"],)
                    )
                    attempt = row(
                        db,
                        "SELECT state,result_json FROM task_attempts WHERE task_id=? ORDER BY attempt_no DESC LIMIT 1",
                        (work["task_id"],),
                    )
                    result = json.loads(attempt["result_json"] or "{}")
                    if (
                        task["state"] in {"preparing", "running", "cancelling"}
                        or attempt["state"] == "unknown"
                        or result.get("outcomeKnown") is False
                        or result.get("inputStopped") is False
                    ):
                        raise DomainError("SWARM_STOP_REQUIRED", 409)
                previous = rows(
                    db, "SELECT * FROM swarm_dependencies WHERE work_id=?", (work["id"],)
                )
                db.execute("DELETE FROM swarm_dependencies WHERE work_id=?", (work["id"],))
                for dep in spec.get("dependencies", []):
                    upstream = row(
                        db,
                        "SELECT id FROM swarm_work_items WHERE swarm_id=? AND member_name=?",
                        (sid, dep["member"]),
                    )
                    if not upstream or upstream["id"] == work["id"]:
                        raise DomainError("INVALID_SWARM_DEPENDENCY")
                    db.execute(
                        "INSERT INTO swarm_dependencies VALUES(?,?,?,?)",
                        (work["id"], upstream["id"], dep.get("revision", 1), dep.get("artifactId")),
                    )
                cycle = db.execute(
                    "WITH RECURSIVE walk(id) AS (SELECT upstream_id FROM swarm_dependencies WHERE work_id=? UNION SELECT d.upstream_id FROM swarm_dependencies d JOIN walk w ON d.work_id=w.id) SELECT 1 FROM walk WHERE id=?",
                    (work["id"], work["id"]),
                ).fetchone()
                if cycle:
                    raise DomainError("SWARM_DEPENDENCY_CYCLE", 409)
                current = rows(
                    db, "SELECT * FROM swarm_dependencies WHERE work_id=?", (work["id"],)
                )
                if work["task_id"] and {tuple(dep.values()) for dep in previous} != {
                    tuple(dep.values()) for dep in current
                }:
                    # Rebinding changes inputs, not the meaning of an already accepted run.
                    db.execute(
                        "UPDATE swarm_work_items SET required_task_revision=MAX(required_task_revision,?) WHERE id=?",
                        (task["revision"] + 1, work["id"]),
                    )
                db.execute(
                    "UPDATE swarm_work_items SET dispatch_error=NULL WHERE id=?", (work["id"],)
                )
                db.execute("UPDATE swarm_groups SET revision=revision+1 WHERE id=?", (sid,))
                value["revision"] += 1
                changed(db, value, "swarm.dependencies_changed")
                enqueue(db, sid, identity())
                return {"id": sid, "revision": value["revision"], "taskId": work["task_id"]}

            return receipt(
                db, owner, spec["commandKey"], {"swarmId": sid, **spec}, apply, swarm_id=sid
            )

        async with self.lock(sid):
            result = await self.db.call(write, write=True)
        self.wakeup.set()
        return result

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
            return {
                "archived": bool(team["archived"]),
                "mainConversationId": team["conversation_id"],
                "work": work,
                "members": members,
                "closedTasks": closed_tasks,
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
                    changed(db, team, "swarm.message_delivered")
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
            elif plan["mode"] == "members" and (len(plan["targets"]) > 1 or plan["includeMain"]):
                result = await self.db.call(
                    lambda db: self._send_group_multicast(
                        db,
                        owner,
                        sid,
                        spec,
                        plan["targets"],
                        include_main=plan["includeMain"],
                        broadcast_out=broadcast,
                    ),
                    write=True,
                )
            else:
                target = plan["targets"][0]
                member, work = target["member"], target["work"]
                explicit_work_id = target["explicitWorkId"]
                explicit_revision = target["explicitTaskRevision"]
                work_task_id = work["task_id"] if work else None
                session_closed = bool(work_task_id and work_task_id in info["closedTasks"])
                if work_task_id and session_closed and not explicit_work_id and member:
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
                    try:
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
                            execution_text=SwarmPlans._format_swarm_chat_message(
                                "human", resolved_spec["text"], private=private
                            ),
                            prompt_mode="chat",
                        )
                    except DomainError as exc:
                        # Rapid follow-up chat messages to an already-waking member never drop or 409.
                        if (
                            exc.code in {"TASK_STEER_PENDING", "TASK_SESSION_CLOSED"}
                            and not explicit_work_id
                            and explicit_revision is None
                            and member is not None
                        ):
                            if exc.code == "TASK_SESSION_CLOSED":
                                result = await self.db.call(
                                    lambda db: self._start_unassigned_member_message(
                                        db,
                                        owner,
                                        sid,
                                        spec,
                                        member["id"],
                                        private=private,
                                        detach_closed_task=True,
                                        broadcast_out=broadcast,
                                    ),
                                    write=True,
                                )
                            else:
                                result = await self.db.call(
                                    lambda db: self._send_group_multicast(
                                        db,
                                        owner,
                                        sid,
                                        spec,
                                        [target],
                                        include_main=False,
                                        private=private,
                                        broadcast_out=broadcast,
                                    ),
                                    write=True,
                                )
                        else:
                            raise
                elif member:
                    if explicit_work_id and private:
                        # Return the original receipt if this exact command was already persisted.
                        def replay_or_start(db):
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
                            return self._start_unassigned_member_message(
                                db,
                                owner,
                                sid,
                                spec,
                                member["id"],
                                private=private,
                                detach_closed_task=session_closed,
                                broadcast_out=broadcast,
                            )

                        result = await self.db.call(replay_or_start, write=True)
                    else:
                        result = await self.db.call(
                            lambda db: self._start_unassigned_member_message(
                                db,
                                owner,
                                sid,
                                spec,
                                member["id"],
                                private=private,
                                detach_closed_task=session_closed,
                                broadcast_out=broadcast,
                            ),
                            write=True,
                        )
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

    @staticmethod
    def _ensure_team_origin(db, team, text, recipient_id=None):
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
        db.execute(
            "UPDATE swarm_groups SET origin_message_id=? WHERE id=?", (origin_mid, team["id"])
        )
        team["origin_message_id"] = origin_mid
        return origin_mid

    @staticmethod
    def _assign_member_work_in_transaction(db, team, member, text, *, detach_closed_task=False):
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
                existing["task_id"] = None
            else:
                return existing, True
        SwarmPlans._ensure_team_origin(db, team, text, member["id"])
        duty = (member["duty"] or "").strip()
        goal = f"{duty}\n\nDirect message:\n{text}" if duty else text
        acceptance = "Respond clearly to the message and share verifiable outputs in the group."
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

    @staticmethod
    def _chat_sender_label(author):
        if author == "human":
            return "用户"
        if author == "main":
            return "Main"
        return author

    @staticmethod
    def _format_swarm_chat_message(author, text, *, private=False):
        body = text.strip()
        if private and author == "human":
            return body
        sender = SwarmPlans._chat_sender_label(author)
        if private:
            return (
                f"{sender} 给你发了私信：\n{body}\n\n"
                f'（回复对方用 `roami swarm say --to {author} "回复内容"`，发群里用 `roami swarm say "回复内容"`）'
            )
        return (
            f"在群聊里，{sender} 找了你：\n{body}\n\n"
            '（群里回复用 `roami swarm say "回复内容"`，私信他人用 `roami swarm say --to 对方名 "私信内容"`）'
        )

    @staticmethod
    def _wake_member_for_message(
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
        work, has_task = SwarmPlans._assign_member_work_in_transaction(db, team, member, text)
        if not has_task:
            return {
                "memberId": member["id"],
                "workId": work["id"],
                "taskId": None,
                "action": "assigned",
            }
        task = row(db, "SELECT * FROM tasks WHERE id=? AND owner_id=?", (work["task_id"], owner))
        if not task:
            work, _ = SwarmPlans._assign_member_work_in_transaction(
                db, team, member, text, detach_closed_task=True
            )
            return {
                "memberId": member["id"],
                "workId": work["id"],
                "taskId": None,
                "action": "assigned",
            }
        closure = session_closure(db, task["id"])
        if closure and closure["state"] in {"closing", "closed"}:
            work, _ = SwarmPlans._assign_member_work_in_transaction(
                db, team, member, text, detach_closed_task=True
            )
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
            "operationId": operation,
            "action": "steered",
        }

    @staticmethod
    def _mark_member_inbox_delivered(db, post_id, member_id):
        db.execute(
            "UPDATE swarm_inbox SET read_ms=COALESCE(read_ms,?) WHERE post_id=? AND member_id=?",
            (now_ms(), post_id, member_id),
        )

    @staticmethod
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
            summary = SwarmPlans._format_swarm_chat_message(
                only["author"], only["text"], private=only["audience"] == "member"
            )
        else:
            lines = [
                f"- {'私信' if item['audience'] == 'member' else '群聊'} · "
                f"{SwarmPlans._chat_sender_label(item['author'])}：{item['text']}"
                for item in items
            ]
            summary = (
                "你刚才收到以下未读消息：\n"
                + "\n".join(lines)
                + '\n\n（群里回复用 `roami swarm say "回复内容"`，私信他人用 `roami swarm say --to 对方名 "私信内容"`）'
            )
        private = any(item["audience"] == "member" for item in items)
        action = SwarmPlans._wake_member_for_message(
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

    def _send_group_multicast(
        self,
        db,
        owner,
        sid,
        spec,
        targets,
        *,
        include_main=False,
        private=False,
        broadcast_out=None,
    ):
        from roami_agent.storage.swarm_inbox import record_post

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
                    "SELECT id,retired_ms,intake_paused FROM swarm_members WHERE swarm_id=? AND id=?",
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
            delivery_key = (
                "swarm.message:"
                + hashlib.sha256(encoded([sid, spec["commandKey"]]).encode()).hexdigest()
            )
            post_spec = dict(spec)
            if member_ids:
                post_spec["recipientMemberId"] = member_ids[0]
            if private:
                first_member = row(
                    db,
                    "SELECT current_work_id FROM swarm_members WHERE swarm_id=? AND id=?",
                    (sid, member_ids[0]),
                )
                if first_member and first_member["current_work_id"]:
                    post_spec["workId"] = first_member["current_work_id"]
            posted, _ = record_post(db, team, post_spec, "human", None, None, delivery_key)
            post_id = posted["id"]
            recipients = []
            for member_id in member_ids:
                if not private:
                    db.execute(
                        "INSERT INTO swarm_inbox(post_id,main_conversation_id,member_id,created_ms) "
                        "SELECT id,NULL,?,created_ms FROM swarm_posts WHERE id=? ON CONFLICT DO NOTHING",
                        (member_id, post_id),
                    )
                wake = SwarmPlans._wake_member_for_message(
                    db,
                    owner,
                    team,
                    member_id,
                    SwarmPlans._format_swarm_chat_message("human", text, private=private),
                    f"{delivery_key}:target:{member_id}",
                    interrupt_active=True,
                    private=private,
                )
                if not private and wake["action"] in {"assigned", "steered"}:
                    SwarmPlans._mark_member_inbox_delivered(db, post_id, member_id)
                recipients.append(wake)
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
            delivery = {
                "kind": "multicast"
                if len(recipients) > 1 or include_main
                else recipients[0]["action"],
                "postId": post_id,
                "recipients": recipients,
                **({"memberId": recipients[0]["memberId"]} if len(recipients) == 1 else {}),
                **({"workId": recipients[0]["workId"]} if len(recipients) == 1 else {}),
                **(
                    {"taskId": recipients[0]["taskId"]}
                    if len(recipients) == 1 and recipients[0].get("taskId")
                    else {}
                ),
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
                changed(db, team, "swarm.message_delivered")
                if broadcast_out is not None:
                    broadcast_out.append(SwarmPlans._latest_broadcast(db, team, post_id))
            else:
                changed(db, team, "swarm.plan_changed")
            return delivery

        return receipt(db, owner, spec["commandKey"], {"swarmId": sid, **spec}, apply, swarm_id=sid)

    @staticmethod
    def _start_unassigned_member_message(
        db,
        owner,
        sid,
        spec,
        recipient_id,
        *,
        private,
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
            if active_pause(db, sid):
                raise DomainError("SWARM_WORK_PAUSED", 409)
            member = row(
                db, "SELECT * FROM swarm_members WHERE swarm_id=? AND id=?", (sid, recipient_id)
            )
            if not member:
                raise DomainError("SWARM_MEMBER_NOT_FOUND", 404)
            if member["retired_ms"] is not None:
                raise DomainError("SWARM_MEMBER_RETIRED", 409)
            if member["intake_paused"]:
                raise DomainError("SWARM_MEMBER_INTAKE_PAUSED", 409)
            work, has_task = SwarmPlans._assign_member_work_in_transaction(
                db, team, member, text, detach_closed_task=detach_closed_task
            )
            if has_task:
                raise DomainError("TASK_REVISION_CHANGED", 409)
            work_id = work["id"]
            delivery_key = (
                "swarm.message:"
                + hashlib.sha256(encoded([sid, spec["commandKey"]]).encode()).hexdigest()
            )
            post_spec = {
                **spec,
                "recipientMemberId": member["id"],
                "workId": work_id,
                "taskRevision": 1,
            }
            posted, _ = record_post(db, team, post_spec, "human", None, None, delivery_key)
            if not private:
                db.execute(
                    "INSERT INTO swarm_inbox(post_id,main_conversation_id,member_id,created_ms,read_ms) "
                    "SELECT id,NULL,?,created_ms,created_ms FROM swarm_posts WHERE id=? ON CONFLICT DO NOTHING",
                    (member["id"], posted["id"]),
                )
            delivery = {
                "kind": "assigned",
                "postId": posted["id"],
                "workId": work_id,
                "memberId": member["id"],
                "taskRevision": 1,
            }
            db.execute(
                "UPDATE swarm_posts SET delivery_json=? WHERE id=?",
                (encoded(delivery), posted["id"]),
            )
            db.execute("UPDATE swarm_groups SET revision=revision+1 WHERE id=?", (sid,))
            team["revision"] += 1
            changed(db, team, "swarm.plan_changed" if private else "swarm.message_delivered")
            if not private and broadcast_out is not None:
                broadcast_out.append(SwarmPlans._latest_broadcast(db, team, posted["id"]))
            return delivery

        return receipt(db, owner, spec["commandKey"], {"swarmId": sid, **spec}, apply, swarm_id=sid)
