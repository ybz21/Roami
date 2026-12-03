import json
from types import SimpleNamespace

import httpx
import pytest
from swarm_socket_fixtures import host_transport
from test_swarm_provider_generations import prepared, setup_generation

from roami_agent.app import create_app
from roami_agent.dispatch.swarm_provider_generations import bind_prepared_member
from roami_agent.protocol.errors import DomainError
from roami_agent.storage.database import row
from roami_agent.storage.swarm_members import MEMBER_MODEL_JOB

pytest_plugins = ["test_swarm_delegations"]


async def member_with_review(delegated_team, monkeypatch):
    runtime, group, member, migration, _ = await setup_generation(delegated_team, monkeypatch)
    await runtime.swarms.migrate_execution("alice", group["id"], migration)
    await runtime.swarms.plan(
        "alice",
        group["id"],
        {
            "commandKey": "work",
            "expectedRevision": 4,
            "items": [
                {
                    "memberId": member["id"],
                    "member": member["name"],
                    "executor": "claude",
                    "title": "Read references",
                    "goal": "Read existing project references",
                    "acceptance": "Report actual evidence",
                }
            ],
        },
    )

    async def memory(*args):
        return {"content": "Original team memory"}

    monkeypatch.setattr(runtime.swarms, "memory_read", memory)
    await runtime.swarms.control(
        "alice", group["id"], {"commandKey": "resume", "expectedRevision": 5, "action": "resume"}
    )
    await runtime.swarms.advance({"id": "assignment", "aggregate_id": group["id"]})

    def settle(db):
        task = row(db, "SELECT * FROM tasks ORDER BY created_ms LIMIT 1")
        run = row(db, "SELECT * FROM task_attempts WHERE task_id=?", (task["id"],))
        evidence = json.dumps(
            {
                "state": "succeeded",
                "inputStopped": True,
                "outcomeKnown": True,
                "summary": "Retained result",
            }
        )
        db.execute("UPDATE tasks SET state='waiting_user' WHERE id=?", (task["id"],))
        db.execute(
            "UPDATE task_attempts SET state='succeeded',result_json=?,session_id='session-claude',"
            "agent_conversation_id='provider-claude',node_id='local',finished_ms=100 WHERE id=?",
            (evidence, run["id"]),
        )
        db.execute(
            "UPDATE jobs SET state='done' WHERE kind='task.run' AND aggregate_id=?", (task["id"],)
        )
        return {
            "commandKey": "change-original-member",
            "taskId": task["id"],
            "expectedGeneration": 2,
            "expectedTaskRevision": task["revision"],
            "expectedRunId": run["id"],
            "expectedModel": "free",
            "model": "saved-alternate",
        }

    spec = await runtime.db.call(settle, write=True)
    return runtime, group, member, spec


async def selection_job(runtime, task_id):
    return await runtime.db.call(
        lambda db: row(
            db, "SELECT * FROM jobs WHERE kind=? AND aggregate_id=?", (MEMBER_MODEL_JOB, task_id)
        )
    )


@pytest.mark.parametrize(
    ("allow_metered", "prepared_successor"), [(False, False), (True, False), (False, True)]
)
async def test_original_member_and_task_survive_a_model_change(
    delegated_team, monkeypatch, allow_metered, prepared_successor
):
    runtime, group, member, spec = await member_with_review(delegated_team, monkeypatch)
    if allow_metered:
        spec["allowMetered"] = True
    session, launch = "session-claude", "prepared-role"
    if prepared_successor:
        session, launch = "successor-session", "prepared-successor"
        spec["expectedGeneration"] = 3

        def bind_successor(db):
            db.execute(
                "UPDATE swarm_members SET execution_generation=3 WHERE id=?", (member["id"],)
            )
            bind_prepared_member(
                db,
                {"owner_id": "alice", "id": group["id"]},
                member,
                3,
                prepared(launch, session=session, model=spec["expectedModel"]),
            )
            db.execute(
                "UPDATE swarm_work_items SET execution_generation=3 WHERE task_id=?",
                (spec["taskId"],),
            )

        await runtime.db.call(bind_successor, write=True)
    calls = []

    async def command(sub, *args, spec=None):
        if sub == "prepared":
            return prepared(launch, session=session, model="saved-alternate")
        assert sub == "select-model" and spec["preparedFrom"] == launch
        calls.append(spec)
        return {
            **spec,
            "sessionId": session,
            "providerConversationId": "provider-claude",
            "proof": {"sourceSha256": "b" * 64},
        }

    runtime.member_model_selections.executor = SimpleNamespace(command=command)
    tid = spec["taskId"]
    original_intent = await runtime.db.call(
        lambda db: row(db, "SELECT intent_json FROM tasks WHERE id=?", (tid,))["intent_json"]
    )
    other = await runtime.swarms.create(
        "alice",
        {
            "name": "Other team",
            "goal": "Continue separate work",
            "commandKey": "other-team",
            "target": {"kind": "project", "projectId": "project-b"},
        },
    )
    path = f"/v1/swarms/{group['id']}/members/{member['id']}/model"
    async with httpx.AsyncClient(
        transport=host_transport(create_app, runtime),
        base_url="http://agent",
        headers={"X-Roami-Owner": "alice"},
    ) as client:
        assert (
            await client.post(path, json=spec, headers={"X-Roami-Owner": "bob"})
        ).status_code == 404
        other_path = f"/v1/swarms/{other['id']}/members/{member['id']}/model"
        assert (await client.post(other_path, json=spec)).status_code == 404
        assert (await client.post(path, json={**spec, "expectedRunId": "stale"})).status_code == 409
        queued = await client.post(path, json=spec)
        assert queued.status_code == 202 and queued.json()["data"]["state"] == "pending"
        assert (await client.post(path, json=spec)).json() == queued.json()
        with pytest.raises(DomainError, match="SWARM_MEMBER_MODEL_SELECTION_PENDING"):
            await runtime.tasks.revisions.request("alice", tid, "Review again", 1, "next")
        with pytest.raises(DomainError, match="SWARM_MEMBER_MODEL_SELECTION_PENDING"):
            await runtime.task_sessions.request("alice", tid, 1, spec["expectedRunId"])

        job = await selection_job(runtime, tid)
        assert "swarm.member.select_model" in runtime.scheduler.control_jobs
        await runtime.scheduler._job(job)
        response = (await client.post(path, json=spec)).json()["data"]
        assert response["state"] == "applied"
        assert calls[0].get("allowMetered", False) is allow_metered and len(calls) == 1
        task = await runtime.db.call(lambda db: row(db, "SELECT * FROM tasks WHERE id=?", (tid,)))
        assert task["state"] == "waiting_user" and task["revision"] == 1
        assert task["intent_json"] == original_intent
        team = await runtime.swarms.snapshot("alice", group["id"], include_memory=False)
        changed = next(item for item in team["members"] if item["id"] == member["id"])
        assert changed["provider"]["generation"] == spec["expectedGeneration"]
        assert changed["provider"]["sessionId"] == session
        assert changed["provider"]["model"] == "saved-alternate"
        assert team["work"][0]["task_id"] == tid

    await runtime.tasks.revisions.request("alice", tid, "Review again", 1, "next")
    await runtime.tasks.revisions.advance()
    next_task = await runtime.db.call(lambda db: row(db, "SELECT * FROM tasks WHERE id=?", (tid,)))
    assert next_task["revision"] == 2
    intent = json.loads(next_task["intent_json"])
    assert intent["model"] == "saved-alternate"
    assert intent["target"]["sessionId"] == session
    assert intent["initialIntent"] == json.loads(original_intent)
    old = await runtime.db.call(
        lambda db: row(
            db, "SELECT result_json FROM task_attempts WHERE id=?", (spec["expectedRunId"],)
        )
    )
    assert json.loads(old["result_json"])["summary"] == "Retained result"


async def test_unknown_selection_never_unblocks_the_original_member_without_proof(
    delegated_team, monkeypatch
):
    runtime, group, member, spec = await member_with_review(delegated_team, monkeypatch)
    selector = runtime.member_model_selections
    attempts = []

    async def command(sub, *args, spec=None):
        if sub == "prepared":
            return prepared("prepared-role", model="saved-alternate")
        attempts.append(spec)
        if len(attempts) == 1:
            raise TimeoutError
        return {
            **spec,
            "sessionId": "someone-else",
            "providerConversationId": "provider-claude",
            "proof": {"sourceSha256": "b" * 64},
        }

    selector.executor = SimpleNamespace(command=command)
    await selector.request("alice", group["id"], member["id"], spec)
    for _ in range(2):
        job = await selection_job(runtime, spec["taskId"])
        await selector.advance(job)
        assert (await selector.request("alice", group["id"], member["id"], spec))[
            "state"
        ] == "pending"
        await runtime.db.call(
            lambda db, job_id=job["id"]: db.execute(
                "UPDATE jobs SET available_ms=0 WHERE id=?", (job_id,)
            ),
            write=True,
        )
    assert attempts[0] == attempts[1]


@pytest.mark.parametrize("action", ["cancel", "binding_changed", "exhausted"])
async def test_member_selection_stops_and_projects_reason(delegated_team, monkeypatch, action):
    from roami_agent.dispatch.native_model_selection import MAX_MODEL_SELECTION_ATTEMPTS

    runtime, group, member, spec = await member_with_review(delegated_team, monkeypatch)
    sid, mid = group["id"], member["id"]
    selector = runtime.member_model_selections
    calls = []

    async def timeout(sub, *args, **kwargs):
        calls.append(sub)
        raise TimeoutError

    selector.executor = SimpleNamespace(command=timeout)
    pending = await selector.request("alice", sid, mid, spec)

    async def status():
        snapshot = await runtime.swarms.snapshot("alice", sid, include_memory=False)
        return next(m["modelSelection"] for m in snapshot["members"] if m["id"] == mid)

    assert await status() == pending
    job = await selection_job(runtime, spec["taskId"])
    if action == "cancel":
        url = f"/v1/swarms/{sid}/members/{mid}/model"
        params = {"commandKey": spec["commandKey"]}
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=create_app(runtime)),
            base_url="http://testserver",
            headers={"X-Roami-Owner": "alice"},
        ) as untrusted:
            denied = await untrusted.delete(url, params=params)
            assert denied.status_code == 403
            assert denied.json()["error"]["code"] == "SWARM_HOST_CREDENTIAL_REQUIRED"
        async with httpx.AsyncClient(
            transport=host_transport(create_app, runtime), base_url="http://testserver"
        ) as client:
            foreign = await client.delete(url, params=params, headers={"X-Roami-Owner": "bob"})
            cancelled = await client.delete(url, params=params, headers={"X-Roami-Owner": "alice"})
        assert foreign.status_code == 404
        assert cancelled.status_code == 200
        assert cancelled.json()["data"]["reason"] == "MODEL_SELECTION_CANCELLED"
        await selector.advance(job)
        assert calls == []
        reason = "MODEL_SELECTION_CANCELLED"
    else:
        for attempt in range(2 if action == "binding_changed" else MAX_MODEL_SELECTION_ATTEMPTS):
            await selector.advance(job)
            await runtime.db.call(
                lambda db: db.execute("UPDATE jobs SET available_ms=0 WHERE id=?", (job["id"],)),
                write=True,
            )
            if attempt == 0:
                with pytest.raises(DomainError, match="MODEL_SELECTION_ALREADY_DISPATCHED"):
                    await selector.cancel("alice", sid, mid, spec["commandKey"])
                if action == "binding_changed":
                    await runtime.db.call(
                        lambda db: db.execute(
                            "UPDATE tasks SET revision=revision+1 WHERE id=?", (spec["taskId"],)
                        ),
                        write=True,
                    )
        assert calls == ["select-model"] + ["observe-model"] * (
            0 if action == "binding_changed" else MAX_MODEL_SELECTION_ATTEMPTS - 1
        )
        reason = (
            "SWARM_MEMBER_MODEL_BINDING_CHANGED"
            if action == "binding_changed"
            else "CODING_EXECUTOR_UNAVAILABLE"
        )
    assert (await status())["state"] == ("rejected" if action == "cancel" else "unconfirmed")
    assert (await status())["reason"] == reason


async def archive_team(runtime, sid):
    team = await runtime.swarms.snapshot("alice", sid, include_memory=False)
    await runtime.swarms.control(
        "alice",
        sid,
        {"commandKey": "archive-team", "expectedRevision": team["revision"], "action": "archive"},
    )


async def close_archived_member(runtime, spec):
    tid = spec["taskId"]
    args = ("alice", tid, spec["expectedTaskRevision"], spec["expectedRunId"])
    calls = []

    async def command(sub, flag, launch):
        assert (sub, flag) == ("close", "--key")
        calls.append(launch)
        return {"state": "closed", "session": "session-claude"}

    runtime.task_sessions.executor = SimpleNamespace(command=command)
    assert (await runtime.task_sessions.request(*args))["state"] == "closing"
    job = await runtime.db.call(
        lambda db: row(
            db, "SELECT * FROM jobs WHERE kind='task.close_session' AND aggregate_id=?", (tid,)
        )
    )
    await runtime.task_sessions.advance(job)
    assert (await runtime.task_sessions.request(*args))["state"] == "closed"
    assert len(calls) == 1


async def test_archived_team_rejects_a_queued_model_selection_before_input(
    delegated_team, monkeypatch
):
    runtime, group, member, spec = await member_with_review(delegated_team, monkeypatch)
    sid, mid = group["id"], member["id"]
    selector = runtime.member_model_selections

    async def no_native_command(*args, **kwargs):
        pytest.fail("archived team received an original model selection")

    selector.executor = SimpleNamespace(command=no_native_command)
    assert (await selector.request("alice", sid, mid, spec))["state"] == "pending"
    await archive_team(runtime, sid)
    await selector.advance(await selection_job(runtime, spec["taskId"]))
    result = await selector.request("alice", sid, mid, spec)
    assert result["state"] == "rejected"
    assert result["reason"] == "SWARM_MEMBER_MODEL_SELECTION_UNAVAILABLE"
    await close_archived_member(runtime, spec)


@pytest.mark.parametrize("archive_at", [None, "pending", "unconfirmed"])
async def test_member_applied_model_with_prepared_timeouts_requires_same_key_observation(
    delegated_team, monkeypatch, archive_at
):
    from roami_agent.dispatch.native_model_selection import MAX_MODEL_SELECTION_ATTEMPTS

    runtime, group, member, spec = await member_with_review(delegated_team, monkeypatch)
    sid, mid = group["id"], member["id"]
    selector = runtime.member_model_selections
    calls = []
    observation_ready = False

    async def command(sub, *args, spec=None):
        calls.append(sub)
        if sub == "prepared":
            if not observation_ready:
                raise TimeoutError
            return prepared("prepared-role", model="saved-alternate")
        return {
            **spec,
            "sessionId": "session-claude",
            "providerConversationId": "provider-claude",
            "proof": {"sourceSha256": "b" * 64},
        }

    selector.executor = SimpleNamespace(command=command)
    await selector.request("alice", sid, mid, spec)
    job = await selection_job(runtime, spec["taskId"])
    for attempt in range(MAX_MODEL_SELECTION_ATTEMPTS):
        await selector.advance(job)
        if attempt == 0 and archive_at == "pending":
            assert (await selector.request("alice", sid, mid, spec))["state"] == "pending"
            await archive_team(runtime, sid)
        await runtime.db.call(
            lambda db: db.execute("UPDATE jobs SET available_ms=0 WHERE id=?", (job["id"],)),
            write=True,
        )

    assert (await selector.request("alice", sid, mid, spec))["state"] == "unconfirmed"
    if archive_at == "unconfirmed":
        await archive_team(runtime, sid)
    with pytest.raises(DomainError, match="SWARM_MEMBER_MODEL_SELECTION_PENDING"):
        await runtime.task_sessions.request("alice", spec["taskId"], 1, spec["expectedRunId"])
    with pytest.raises(DomainError, match="SWARM_MEMBER_MODEL_SELECTION_PENDING"):
        await runtime.tasks.revisions.request("alice", spec["taskId"], "Continue", 1, "blocked")
    with pytest.raises(DomainError, match="SWARM_MEMBER_MODEL_SELECTION_PENDING"):
        await selector.request("alice", sid, mid, {**spec, "commandKey": "another-model"})
    before = list(calls)
    await selector.advance(job)
    assert calls == before and calls.count("select-model") == 1

    observation_ready = True
    url = f"/v1/swarms/{sid}/members/{mid}/model/reconcile"
    params = {"commandKey": spec["commandKey"]}
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=create_app(runtime)),
        base_url="http://testserver",
        headers={"X-Roami-Owner": "alice"},
    ) as untrusted:
        denied = await untrusted.post(url, params=params)
        assert denied.status_code == 403
        assert denied.json()["error"]["code"] == "SWARM_HOST_CREDENTIAL_REQUIRED"
    async with httpx.AsyncClient(
        transport=host_transport(create_app, runtime), base_url="http://testserver"
    ) as client:
        assert (
            await client.post(url, params=params, headers={"X-Roami-Owner": "bob"})
        ).status_code == 404
        result = await client.post(url, params=params, headers={"X-Roami-Owner": "alice"})
    assert result.status_code == 200
    assert result.json()["data"]["state"] == "applied"
    assert calls == [*before, "observe-model", "prepared"]
    await selector.reconcile("alice", sid, mid, spec["commandKey"])
    assert calls == [*before, "observe-model", "prepared"]
    if archive_at:
        team = await runtime.swarms.snapshot("alice", sid, include_memory=False)
        assert team["archived"]
        with pytest.raises(DomainError, match="SWARM_MEMBER_MODEL_SELECTION_UNAVAILABLE"):
            await selector.request(
                "alice",
                sid,
                mid,
                {
                    **spec,
                    "commandKey": "after-archiving",
                    "expectedModel": spec["model"],
                    "model": "free",
                },
            )
        await close_archived_member(runtime, spec)
        return
    await runtime.tasks.revisions.request("alice", spec["taskId"], "Continue", 1, "released")
    await runtime.tasks.revisions.advance()
    task = (await runtime.tasks.get("alice", spec["taskId"]))["task"]
    assert task["revision"] == 2
    assert json.loads(task["intent_json"])["model"] == spec["model"]
