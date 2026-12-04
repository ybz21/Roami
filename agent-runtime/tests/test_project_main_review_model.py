import asyncio

import httpx
import pytest
from test_project_main_execution import setup_main
from test_runtime import until
from test_source_reply_review import ReviewModel

from roami_agent.coordinator.main_review_model import configure_review_model
from roami_agent.protocol.errors import DomainError
from roami_agent.providers.gateway_model_directory import require_gateway_model
from roami_agent.providers.live_model import LiveModel
from roami_agent.replies.source_review import SourceReplyReview
from roami_agent.storage.database import row
from roami_okr.runtime import create_app

pytest_plugins = ["test_project_main_wakeup"]


async def test_review_model_lookup_accepts_qualified_gateway_id(monkeypatch):
    qualified = "roami.gateway/rack-a/node-a/inference/pool/review"
    record = {
        "id": "review",
        "gatewayModelId": qualified,
        "enabled": True,
        "configured": True,
        "pricing": "confirmed-free",
    }

    def directory(request):
        assert dict(request.url.params) == {
            "route": qualified,
            "enabled": "true",
            "free": "true",
        }
        return httpx.Response(200, json={"data": {"models": [record]}})

    monkeypatch.setattr(
        "roami_agent.providers.gateway_model_directory.httpx.AsyncHTTPTransport",
        lambda **_: httpx.MockTransport(directory),
    )
    await require_gateway_model("fixture", qualified, allow_metered=False)
    record["pricing"] = "advertised-zero"
    with pytest.raises(DomainError, match="MODEL_NOT_CONFIGURED"):
        await require_gateway_model("fixture", qualified, allow_metered=False)


async def test_review_model_lookup_accepts_gateway_alias(monkeypatch):
    alias = "team-review"
    record = {
        "id": "internal-route",
        "gatewayAlias": alias,
        "enabled": True,
        "configured": True,
        "pricing": "confirmed-free",
    }

    def directory(request):
        assert request.url.params["route"] == alias
        return httpx.Response(200, json={"data": {"models": [record]}})

    monkeypatch.setattr(
        "roami_agent.providers.gateway_model_directory.httpx.AsyncHTTPTransport",
        lambda **_: httpx.MockTransport(directory),
    )
    await require_gateway_model("fixture", alias, allow_metered=False)


async def test_review_route_can_change_before_a_queued_turn_starts(wake_runtime, monkeypatch):
    runtime, main, launch, _, _ = await setup_main(wake_runtime, monkeypatch)
    await runtime.main_executions.configure("alice", main["id"], launch)

    async def gateway(_socket, model, *, allow_metered):
        assert model == "review-alt" and not allow_metered

    monkeypatch.setattr("roami_agent.coordinator.main_review_model.require_gateway_model", gateway)
    turn = await runtime.chat.submit("alice", main["id"], "queued-review-turn", "Read the plan")
    update = {
        "commandKey": "choose-review",
        "projectId": "project",
        "expectedGeneration": 1,
        "expectedReviewRevision": 0,
        "model": "review-alt",
    }
    selected = await configure_review_model(runtime.main_executions, "alice", main["id"], update)
    assert selected == {"revision": 1, "model": "review-alt", "freeOnly": True}

    def claim(db):
        assert row(db, "SELECT state FROM turns WHERE id=?", (turn["turnId"],))["state"] == "queued"
        db.execute("UPDATE turns SET state='running' WHERE id=?", (turn["turnId"],))

    await runtime.db.call(claim, write=True)
    with pytest.raises(DomainError, match="MAIN_BUSY"):
        await configure_review_model(
            runtime.main_executions,
            "alice",
            main["id"],
            {**update, "commandKey": "change-running-review", "expectedReviewRevision": 1},
        )


async def test_independent_review_route_cas_keeps_project_and_native_models_separate(
    wake_runtime, monkeypatch
):
    runtime, main, launch, _, _ = await setup_main(wake_runtime, monkeypatch)
    await runtime.main_executions.configure("alice", main["id"], launch)
    home = await runtime.conversations.main("alice")
    default = ReviewModel([])
    default.model = "free"
    live = LiveModel(default)

    async def verdict():
        assert live.snapshot.readers == 1
        return {"accepted": True, "feedback": "Independent project review"}

    chosen = ReviewModel([verdict])
    chosen.model = "review-alt"

    def with_model(model, *, free_only):
        assert (model, free_only) == ("review-alt", False)
        return chosen

    default.with_model = with_model
    runtime.loop.reply_reviewer = SourceReplyReview(runtime.db, lambda: live)
    admissions = []

    async def gateway(_socket, model, *, allow_metered):
        admissions.append((model, allow_metered))
        if not allow_metered or model != "review-alt":
            raise DomainError("MODEL_NOT_CONFIGURED", 409)

    monkeypatch.setattr("roami_agent.coordinator.main_review_model.require_gateway_model", gateway)
    route = f"/v1/conversations/{main['id']}/execution"
    update = {
        "commandKey": "save-review",
        "projectId": "project",
        "expectedGeneration": 1,
        "expectedReviewRevision": 0,
        "model": "review-alt",
        "allowMetered": True,
    }
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=create_app(runtime)),
        base_url="http://agent",
        headers={"X-Roami-Owner": "alice"},
    ) as client:
        assert (
            await client.put(route + "/review-model", json=update, headers={"X-Roami-Owner": "bob"})
        ).status_code == 404
        assert not admissions
        assert (
            await client.put(route + "/review-model", json={**update, "allowMetered": False})
        ).status_code == 409
        selected = await client.put(route + "/review-model", json=update)
        assert selected.status_code == 200, selected.text
        assert (await client.put(route + "/review-model", json=update)).json() == selected.json()
        assert len(admissions) == 2
        current = (await client.get(route)).json()["data"]
        assert current["reviewRoute"] == {"revision": 1, "model": "review-alt", "freeOnly": False}
        assert current["model"] == "free" and current["sessionId"] == "native-session"
        assert (
            await client.put(
                route + "/review-model", json={**update, "commandKey": "a-stale-selection"}
            )
        ).status_code == 409
        project_turn = {"owner_id": "alice", "conversation_id": main["id"], "id": "turn"}
        project_loop = await runtime.main_executions.loop_for(runtime.loop, project_turn)
        home_turn = {**project_turn, "conversation_id": home["id"]}
        home_loop = await runtime.main_executions.loop_for(runtime.loop, home_turn)
        assert project_loop.model.model == "free" and project_loop.review_route == (
            "review-alt",
            False,
        )
        assert home_loop is runtime.loop and home_loop.review_route is None
        await runtime.start()
        turn = await runtime.chat.submit("alice", main["id"], "review-turn", "Read the team plan")
        await until(
            runtime.db,
            lambda db: row(
                db, "SELECT id FROM turns WHERE id=? AND state='completed'", (turn["turnId"],)
            ),
        )
        assert len(chosen.requests) == 1 and not default.requests
        if runner := runtime.turn_tasks.get(turn["turnId"]):
            await asyncio.wait_for(asyncio.shield(runner), timeout=5)
        assert live.snapshot.readers == 0
        clear = await client.put(
            route + "/review-model",
            json={
                **update,
                "commandKey": "clear-review",
                "expectedReviewRevision": 1,
                "model": None,
                "allowMetered": False,
            },
        )
        assert clear.status_code == 200
        assert (
            await runtime.main_executions.loop_for(runtime.loop, project_turn)
        ).review_route is None
