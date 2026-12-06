import httpx
from test_approval_gate import gate as gate_fixture
from test_swarm_action_approval import chain as chain_fixture
from test_swarm_coordination import coordination as coordination_fixture
from test_swarm_delegations import delegated_team as delegated_team_fixture
from test_swarm_goal_pulse import complete, configure, due
from test_swarm_goal_pulse import goal as goal_fixture

from roami_agent.protocol.identity import now_ms
from roami_agent.server.http import create_app
from roami_agent.storage import approval_gate

gate = gate_fixture
chain = chain_fixture
coordination = coordination_fixture
delegated_team = delegated_team_fixture
goal = goal_fixture


async def read(client, path, owner="alice"):
    response = await client.get(path, headers={"X-Roami-Owner": owner})
    assert response.status_code == 200, response.text
    return response.json()["data"]


async def test_pulse_is_owner_scoped_and_reads_current_health_and_recorded_beats(goal, monkeypatch):
    await configure(goal)
    await complete(goal, await due(goal, 1800), 1800, monkeypatch)
    app = create_app(goal.runtime, manage_lifecycle=False)
    path = f"/v1/swarms/{goal.sid}/pulse"
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=app), base_url="http://pulse"
    ) as client:
        assert (await client.get(path)).status_code == 422
        assert (await client.get(path, headers={"X-Roami-Owner": "other"})).status_code == 404
        data = await read(client, path)
        assert data["state"] == "healthy"
        assert data["goal"]["nextDueMs"] == 2700
        assert data["history"][0]["atMs"] == 1800
        assert data["members"][0]["id"] == "main"
        assert data["members"][1]["history"] == [{"atMs": 1800, "state": "healthy"}]
        assert data["counts"] == {"healthy": 2}

        def degrade(db):
            db.execute(
                "UPDATE swarm_member_health SET consecutive_failures=2 WHERE member_id=?",
                (goal.work["memberId"],),
            )

        await goal.runtime.db.call(degrade, write=True)
        assert (await read(client, path))["state"] == "degraded"


async def test_pulse_prioritizes_authoritative_fences_and_never_updates_the_ledgers(gate):
    path = gate.path.removesuffix("/approvals") + "/pulse"
    sid = gate.team["id"]
    member_id = gate.card["memberId"]
    cid = gate.team["mainConversationId"]
    turn_id = gate.original_turn["id"]
    stamp = now_ms()

    def seed(db):
        event_id = db.execute("SELECT max(id) FROM events").fetchone()[0]
        db.execute(
            "UPDATE swarm_member_health SET consecutive_failures=3,suggested_event_id=?,"
            "suggestion_reason='consecutive_failures' WHERE member_id=?",
            (event_id, member_id),
        )
        db.execute(
            "INSERT INTO swarm_recovery_attempts(swarm_id,fence_token,step,status,detail_json,created_ms) "
            "VALUES(?,'attempt-1','evidence','blocked','{\"code\":\"SWARM_RECOVERY_EVIDENCE_PENDING\"}',?)",
            (sid, stamp),
        )
        db.execute(
            "INSERT INTO tool_call_reconciliations(id,tool_call_id,turn_id,lease_epoch,owner_id,"
            "prompt_id,intent_id,task_revision,outcome,evidence_key,decided_ms) "
            "VALUES('diagnostic','fixture',?,1,'alice','fixture','fixture',1,'needs_human','fixture',?)",
            (turn_id, stamp),
        )
        db.execute(
            "INSERT INTO tool_call_reconciliations(id,tool_call_id,turn_id,lease_epoch,owner_id,"
            "prompt_id,intent_id,task_revision,outcome,evidence_key,decided_ms) "
            "VALUES('wrong-owner','other',?,1,'other','fixture','fixture',1,'needs_human','fixture',?)",
            (turn_id, stamp),
        )
        assert (
            db.execute("SELECT conversation_id FROM turns WHERE id=?", (turn_id,)).fetchone()[0]
            == cid
        )

    def ledgers(db):
        return list(db.iterdump())

    await gate.runtime.db.call(seed, write=True)
    before = await gate.runtime.db.call(ledgers)
    waiting = await read(gate.host, path)
    assert waiting["state"] == "waiting_approval"
    assert waiting["recovery"]["blocked"] and waiting["recovery"]["unresolvedCount"] == 1
    assert waiting["recovery"]["lastAttempt"]["code"] == "SWARM_RECOVERY_EVIDENCE_PENDING"
    (card,) = waiting["approvals"]
    assert card["intentId"] == gate.card["intentId"]
    assert {key: card[key] for key in ("baseVersionId", "taskRevision", "manifestSha256")} == {
        key: gate.payload[key] for key in ("baseVersionId", "taskRevision", "manifestSha256")
    }
    assert (
        card["summary"] and card["sla"]["dueAtMs"] == card["requestedAtMs"] + approval_gate.SLA_MS
    )
    assert (
        waiting["members"][1]["retirementSuggestion"]["noticeCode"] == "MEMBER_RETIREMENT_SUGGESTED"
    )
    assert await gate.runtime.db.call(ledgers) == before

    async def update(sql, args):
        await gate.runtime.db.call(lambda db: db.execute(sql, args).rowcount, write=True)

    await update(
        "UPDATE swarm_goal_pulse SET breaker_opened_ms=?,breaker_attempts=12,stall_reason='WORKSPACE_BUSY' WHERE swarm_id=?",
        (stamp, sid),
    )
    stalled = await read(gate.host, path)
    assert stalled["state"] == "stalled" and stalled["recovery"]["breakerOpen"]
    await update("UPDATE swarm_groups SET paused=1 WHERE id=?", (sid,))
    paused = await read(gate.host, path)
    assert paused["state"] == "paused" and paused["recovery"]["breakerOpen"]
    assert (await gate.host.get(path, headers={"X-Roami-Owner": "other"})).status_code == 404
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=gate.app), base_url="http://pulse"
    ) as client:
        assert (await read(client, path))["state"] == "paused"
