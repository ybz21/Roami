"""Exercise the team lifecycle with the standalone runtime entry points."""

import copy
from types import SimpleNamespace

import httpx
from test_native_main import stopped
from test_runtime import ConversationModel, until

from roami_agent.app import Runtime, create_app
from roami_agent.coordinator.main_execution import main_binding
from roami_agent.dispatch.swarm_delegations import SwarmDelegations
from roami_agent.storage.database import Database, row


async def test_independent_team_keeps_its_delegation_and_native_models_after_restart(
    store, monkeypatch
):
    goal = "Keep reviewing the release checks with the same member."
    owner = "alice"
    first = Runtime(store, ConversationModel())
    conversation = await first.conversations.create(owner, "Release checks")
    cid = conversation["id"]
    origin = await first.conversations.accept(owner, cid, "original", goal)
    turn = await first.mailbox.claim(
        await store.call(
            lambda db: row(db, "SELECT * FROM jobs WHERE aggregate_id=?", (origin["turnId"],))
        )
    )
    binding = {"conversation": cid, "turnId": turn["id"], "leaseEpoch": turn["lease_epoch"]}
    team = await first.swarms.create(
        owner,
        {"commandKey": "create", "name": "Release", "goal": goal, "mainConversationId": cid},
        binding=binding,
    )
    assert await first.swarms.identity(owner, team["id"]) == {
        "mainConversationId": cid,
        "archived": False,
        "scope": {"kind": "general"},
    }
    members = await first.swarms.register_members(
        owner,
        team["id"],
        {
            "commandKey": "register",
            "expectedRevision": 1,
            "members": [{"name": "Verifier", "executor": "claude", "duty": "Check the results."}],
        },
    )
    delegation = await SwarmDelegations(store).enable(
        owner,
        team["id"],
        {
            "commandKey": "delegate",
            "expectedDelegationRevision": 0,
            "sourceQuote": goal,
            "memberIds": [members["members"][0]["id"]],
        },
        binding=binding,
    )
    mid = await first.journal.start(turn)
    await first.journal.finish(
        turn, mid, "Goal recorded.", [], None, 1, final=True, completion=None
    )

    directory = str(store.data_root)
    prepared = {
        "ready": True,
        "launchKey": "prepared-main",
        "sessionId": "native-main-session",
        "executor": "claude",
        "configuredModel": "free",
        "sessionBinding": {
            "id": "native-main-session",
            "name": "native-main-session",
            "nativeProcessIdentity": "linux:15:100",
            "pane": "pane",
            "created": "123",
            "providerConversationId": "provider-main",
            "hostProof": "host",
            "directoryProof": "directory",
            "directory": directory,
        },
        "workspace": {"directory": directory},
    }
    native_launches = []

    async def command(sub, *args, **kwargs):
        if sub == "recovery-status":
            return {
                "state": "ready",
                "sessionId": prepared["sessionId"],
                "providerId": "provider-main",
                "executor": "claude",
                "configuredModel": prepared["configuredModel"],
                "allowMetered": False,
            }
        if sub == "prepared":
            return copy.deepcopy(prepared)
        if sub == "select-model":
            spec = kwargs["spec"]
            prepared["configuredModel"] = spec["model"]
            return {
                **spec,
                "sessionId": "native-main-session",
                "providerConversationId": "provider-main",
                "proof": {"sourceSha256": "a" * 64, "promptId": "model-command"},
            }
        if sub == "launch":
            native_launches.append(kwargs["spec"])
            current = await reopened.call(lambda db: main_binding(db, owner, cid))
            return stopped({**current, "binding": prepared["sessionBinding"]})
        raise AssertionError(sub)

    async def require_model(socket, model, *, allow_metered):
        assert model == "saved-review-model" and allow_metered is False

    monkeypatch.setattr(
        "roami_agent.coordinator.main_review_model.require_gateway_model", require_model
    )
    first.main_executions.executor = SimpleNamespace(command=command)
    path = f"/v1/conversations/{cid}/execution"

    def client(runtime):
        return httpx.AsyncClient(
            transport=httpx.ASGITransport(app=create_app(runtime, manage_lifecycle=False)),
            base_url="http://agent",
            headers={"X-Roami-Owner": owner},
        )

    async with client(first) as api:
        response = await api.get(path)
        assert response.status_code == 200 and response.json()["data"]["generation"] == 0
        installed = await api.patch(
            path,
            json={
                "commandKey": "bind",
                "expectedGeneration": 0,
                "executor": "claude",
                "model": "free",
                "preparedLaunchKey": "prepared-main",
            },
        )
        assert installed.status_code == 200, installed.text
        model_request = {
            "commandKey": "select",
            "expectedGeneration": 1,
            "expectedModel": "free",
            "model": "saved-main-model",
        }
        selection_url = path + "/model"
        pending = await api.post(selection_url, json={**model_request, "commandKey": "cancel"})
        assert pending.status_code == 202, pending.text
        cancelled = await api.delete(selection_url, params={"commandKey": "cancel"})
        assert cancelled.status_code == 200, cancelled.text
        assert cancelled.json()["data"]["state"] == "rejected"
        selected = await api.post(selection_url, json=model_request)
        assert selected.status_code == 202 and selected.json()["data"]["state"] == "pending"
        await first.main_model_selections.advance(
            await store.call(
                lambda db: row(
                    db,
                    "SELECT * FROM jobs WHERE kind='project.main.select_model' AND state='queued'",
                )
            )
        )
        reconciled = await api.post(selection_url + "/reconcile", params={"commandKey": "select"})
        assert reconciled.status_code == 200, reconciled.text
        assert reconciled.json()["data"]["state"] == "applied"
        review = await api.patch(
            path + "/review-model",
            json={
                "commandKey": "review",
                "expectedGeneration": 1,
                "expectedReviewRevision": 0,
                "model": "saved-review-model",
            },
        )
        assert review.status_code == 200, review.text
        persisted = (await api.get(path)).json()["data"]
        assert persisted["model"] == "saved-main-model"
        assert persisted["reviewRoute"] == {
            "model": "saved-review-model",
            "revision": 1,
            "freeOnly": True,
        }
        assert "projectId" not in persisted
    await first.close()
    await store.close()

    reopened = Database(store.path, store.data_root, managed=False)
    await reopened.open()
    second = Runtime(reopened, ConversationModel(), executor=SimpleNamespace(command=command))

    async def probe_fixture(route):
        assert route["model"] == "saved-main-model" and route["freeOnly"]
        return [
            {"layer": "configuration", "status": "ok"},
            {"layer": "cache", "status": "miss"},
            {"layer": "admission", "status": "ok"},
        ]

    second.preflight.route_check = probe_fixture
    try:
        async with client(second) as api:
            assert (await api.get(path)).json()["data"] == persisted
            wake = f"/v1/swarms/{team['id']}/goal/wake"
            for key in ("release-candidate", "final-check"):
                payload = {"delegationId": delegation["delegationId"], "key": key}
                receipt = (await api.post(wake, json=payload)).json()["data"]
                assert (await api.post(wake, json=payload)).json()["data"]["jobId"] == receipt[
                    "jobId"
                ]
        await second.start()
        await until(
            reopened,
            lambda db: (
                row(
                    db,
                    "SELECT COUNT(*) AS done FROM turns WHERE conversation_id=? "
                    "AND trigger_kind='continuation' AND state='completed'",
                    (cid,),
                )["done"]
                == 2
            ),
            timeout=15,
        )
        assert len(native_launches) == 2
        assert all(call["sessionId"] == prepared["sessionId"] for call in native_launches)
        assert all(goal in call["prompt"] for call in native_launches)
        assert (await SwarmDelegations(reopened).current(owner, team["id"]))[
            "source_message_id"
        ] == origin["messageId"]
    finally:
        await second.close()
        await reopened.close()
