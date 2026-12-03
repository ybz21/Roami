"""Verify setup against the original native bindings, saved routes and Cron run receipts."""

import asyncio
import json
from datetime import datetime
from zoneinfo import ZoneInfo

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.providers.native_conversation import NativeConversation
from roami_agent.server.model_verification import verified_routes
from roami_agent.storage.okr_facade import current_delegation, owned, row, rows
from roami_okr.goal_schedule import SCHEDULE, digest
from roami_okr.intake import assert_project_main
from roami_okr.main_execution import main_binding

JOB_KIND = "project.schedule.verify"


def queue_verification(db, wake_job):
    db.execute(
        "INSERT OR IGNORE INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
        "VALUES(?,?,?,?,?,'queued',?)",
        (identity(), JOB_KIND, wake_job, f"{JOB_KIND}:{wake_job}", "{}", now_ms() + 5000),
    )


class ProjectReadiness:
    def __init__(self, runtime, schedule):
        self.runtime, self.schedule, self.db = runtime, schedule, runtime.db

    @staticmethod
    def scope(db, owner, cid):
        owned(db, owner, cid)
        team = row(
            db,
            "SELECT g.id,g.scope_project_id,d.id AS delegation_id,d.member_ids_json "
            "FROM swarm_groups g JOIN swarm_goal_delegations d ON d.swarm_id=g.id AND d.revoked_ms IS NULL "
            "WHERE g.owner_id=? AND g.conversation_id=? AND g.archived=0",
            (owner, cid),
        )
        if not team:
            raise DomainError("SWARM_DELEGATION_REQUIRED", 409)
        assert_project_main(db, owner, cid, team["scope_project_id"])
        goal = current_delegation(db, owner, team["id"], team["delegation_id"], allow_paused=True)
        return {
            "projectId": goal["projectId"],
            "mainConversationId": cid,
            "swarmId": team["id"],
            "delegationId": goal["id"],
        }, team

    @staticmethod
    def member_bindings(db, owner, team):
        return rows(
            db,
            "SELECT m.id AS member_id,m.executor,p.* FROM swarm_members m "
            "LEFT JOIN swarm_member_provider_generations p ON p.member_id=m.id "
            "AND p.generation=m.execution_generation AND p.executor=m.executor "
            "AND p.model=m.model AND p.owner_id=? AND p.swarm_id=m.swarm_id "
            "WHERE m.swarm_id=? AND m.retired_ms IS NULL "
            "AND m.id IN (SELECT value FROM json_each(?)) ORDER BY m.id",
            (owner, team["id"], team["member_ids_json"]),
        )

    async def session(self, binding):
        if not binding or not binding.get("launch_key") or not self.runtime.executor:
            return {"live": False, "reason": "NATIVE_BINDING_MISSING"}
        try:
            proof = await self.runtime.executor.command("prepared", "--key", binding["launch_key"])
            original = json.loads(binding["binding_json"])
            NativeConversation({**binding, "binding": original}, {}, None).verify(
                {"session": proof.get("sessionId"), "sessionBinding": proof.get("sessionBinding")}
            )
            if proof.get("ready") is not True or proof.get("configuredModel") != binding["model"]:
                raise DomainError("NATIVE_BINDING_UNCONFIRMED", 409)
        except (DomainError, OSError, TimeoutError) as exc:
            return {"live": False, "reason": getattr(exc, "code", "NATIVE_BINDING_UNCONFIRMED")}
        return {"live": True, "generation": binding["generation"], "model": binding["model"]}

    async def verify(self, owner, cid):
        def read(db):
            scope, team = self.scope(db, owner, cid)
            return scope, main_binding(db, owner, cid), self.member_bindings(db, owner, team), team

        scope, main, members, team = await self.db.call(read)
        main_state, schedule, *members_state = await asyncio.gather(
            self.session(main),
            self.schedule_state(owner, scope),
            *(self.session(member) for member in members),
        )
        valid_members = (
            bool(members)
            and len(members) == len(json.loads(team["member_ids_json"]))
            and all(item["live"] for item in members_state)
        )
        routes = verified_routes(self.runtime.settings, self.db.data_root)
        if await self.db.call(read) != (scope, main, members, team):
            raise DomainError("PROJECT_READINESS_CHANGED", 409)
        return {
            "ready": all(
                (main_state["live"], valid_members, routes, schedule["verifiedScheduledTrigger"])
            ),
            "main": main_state,
            "members": [
                {"memberId": member["member_id"], **state}
                for member, state in zip(members, members_state, strict=True)
            ],
            "modelRoutesVerified": routes,
            "schedule": schedule,
        }

    async def schedule_state(self, owner, scope):
        async def reconcile(*args):
            return await self.reconcile(owner, *args)

        try:
            return await self.schedule.read(scope, reconcile=reconcile)
        except (DomainError, OSError, TimeoutError) as exc:
            return {
                "verifiedScheduledTrigger": False,
                "reason": getattr(exc, "code", "GOAL_SCHEDULE_UNAVAILABLE"),
            }

    async def reconcile(self, owner, scope, config, raw, binding, due_slots):
        zone = ZoneInfo(config["timezone"])
        results = await asyncio.gather(
            *(
                self.schedule.query(
                    "plugin", "run", "roam.cron:runs", "--name", job["name"], "--limit", "10"
                )
                for _, _, job in due_slots
            )
        )
        for runs in results:
            if not isinstance(runs, dict) or not isinstance(runs.get("runs"), list):
                raise DomainError("GOAL_SCHEDULE_UNAVAILABLE", 503)
        for (_, slot, job), runs in zip(due_slots, results, strict=True):
            fingerprint = digest(job["command"].encode())
            for run in runs["runs"]:
                try:
                    if (
                        run["name"] != job["name"]
                        or run["action"] != "exec"
                        or run["trigger"] != "schedule"
                        or run["ok"] is not True
                        or run["exit"] != 0
                        or run.get("commandSha256") != fingerprint
                    ):
                        continue
                    receipt = json.loads(run["output"])
                    marker = {
                        "delegationId": scope["delegationId"],
                        "timezone": config["timezone"],
                        "slot": slot,
                        "date": datetime.fromtimestamp(run["at"], zone).date().isoformat(),
                    }
                    if (
                        receipt["state"] != "accepted"
                        or receipt["delivered"] is not True
                        or receipt["projectId"] != scope["projectId"]
                        or receipt["conversationId"] != scope["mainConversationId"]
                        or receipt["swarmId"] != scope["swarmId"]
                        or receipt["dailySlot"] != marker
                    ):
                        continue
                    if not await self.db.call(
                        lambda db, job_id=receipt["jobId"], marker=marker, at=run["at"]: (
                            self.match_wake(db, owner, scope, job_id, marker, at)
                        )
                    ):
                        continue
                except (KeyError, ValueError, OverflowError, TypeError, OSError):
                    continue
                evidence = {
                    "verifiedScheduledTrigger": True,
                    "scheduledTriggerJobId": receipt["jobId"],
                }
                return evidence, await self.write_verification(config, raw, binding, True)
        return {"verifiedScheduledTrigger": False}, await self.write_verification(
            config, raw, binding, False
        )

    async def write_verification(self, config, raw, binding, verified):
        if config.get("verifiedScheduledTrigger", False) is verified:
            return raw
        content = (
            json.dumps(
                config | {"verifiedScheduledTrigger": verified}, ensure_ascii=False, indent=2
            )
            + "\n"
        )
        await self.schedule.files.write(
            {"path": SCHEDULE, "content": content, "expectedSha256": digest(raw)}, binding
        )
        return content.encode()

    @staticmethod
    def match_wake(db, owner, scope, job_id, marker, at):
        if ProjectReadiness.scope(db, owner, scope["mainConversationId"])[0] != scope:
            return False
        wake = row(
            db,
            "SELECT payload_json FROM jobs WHERE id=? AND kind='swarm.goal.daily' AND aggregate_id=?",
            (job_id, scope["swarmId"]),
        )
        if not wake:
            return False
        payload = json.loads(wake["payload_json"])
        return (
            payload["ownerId"] == owner
            and payload["dailySlot"] == marker
            and abs(payload.get("acceptedMs", 0) - at * 1000) < 180_000
        )

    async def advance(self, job):
        wake = await self.db.call(
            lambda db: row(
                db,
                "SELECT j.payload_json,g.conversation_id FROM jobs j "
                "JOIN swarm_groups g ON g.id=j.aggregate_id WHERE j.id=? AND j.kind='swarm.goal.daily'",
                (job["aggregate_id"],),
            )
        )
        verified = False
        if wake:
            payload = json.loads(wake["payload_json"])
            try:
                scope, _ = await self.db.call(
                    lambda db: self.scope(db, payload["ownerId"], wake["conversation_id"])
                )
            except DomainError:
                pass
            else:
                if scope["delegationId"] == payload["dailySlot"]["delegationId"]:
                    result = await self.schedule_state(payload["ownerId"], scope)
                    verified = result["verifiedScheduledTrigger"]
        retry = not verified and job["attempts"] < 2
        await self.db.call(
            lambda db: db.execute(
                "UPDATE jobs SET state=?,attempts=attempts+1,available_ms=? WHERE id=? AND state='queued'",
                ("queued" if retry else "done", now_ms() + 20000, job["id"]),
            ),
            write=True,
        )
