"""Plan construction, validation, dependency DAG management, and lifecycle control."""

import json
import sqlite3

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.executor_kind import is_executor
from roami_agent.protocol.identity import identity
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_repository import (
    dependency_ready,
    enqueue,
    group,
    receipt,
)
from roami_agent.storage.swarm_scopes import require_scope


def _changed(*args, **kwargs):
    from roami_agent.dispatch import swarm_plans

    return swarm_plans.changed(*args, **kwargs)


class SwarmPlanBuilderMixin:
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
                _changed(db, value, "swarm.plan_changed")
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
                _changed(db, value)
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
                _changed(db, value, "swarm.dependencies_changed")
                enqueue(db, sid, identity())
                return {"id": sid, "revision": value["revision"], "taskId": work["task_id"]}

            return receipt(
                db, owner, spec["commandKey"], {"swarmId": sid, **spec}, apply, swarm_id=sid
            )

        async with self.lock(sid):
            result = await self.db.call(write, write=True)
        self.wakeup.set()
        return result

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
