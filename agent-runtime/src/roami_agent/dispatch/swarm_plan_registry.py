"""Team creation, member/roster lifecycle, profile, memory, snapshots, and context views."""

import asyncio
import hashlib
import sqlite3

from roami_agent.context.execution_brief import execution_prompt
from roami_agent.dispatch.swarm_work_control import work_pause_view
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.context_admission import assert_context_admitted
from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_coordination_admission import for_turn
from roami_agent.storage.swarm_memory import page_memory
from roami_agent.storage.swarm_repository import (
    apply_current_work,
    enqueue,
    group,
    post_page,
    receipt,
    scope_view,
    snapshot,
    unavailable_current_work,
)
from roami_agent.storage.swarm_scopes import project_scope
from roami_agent.storage.swarm_state_machine import reconcile_rounds
from roami_agent.storage.transcript_repository import owned


def _changed(*args, **kwargs):
    from roami_agent.dispatch import swarm_plans

    return swarm_plans.changed(*args, **kwargs)


class SwarmPlanRegistryMixin:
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
                _changed(db, value, "swarm.created")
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
                _changed(db, value, "swarm.members_changed")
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

    async def retry_member(self, owner, sid, member_id, spec):
        from roami_agent.dispatch.swarm_member_config import retry_member

        async with self.lock(sid):
            result = await self.db.call(
                lambda db: retry_member(db, owner, sid, member_id, spec), write=True
            )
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
                    _changed(db, team, "swarm.profile.changed")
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
