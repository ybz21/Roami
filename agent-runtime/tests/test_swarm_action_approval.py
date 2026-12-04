"""Verify approval against the same receipts and retained bytes as coordinated Main."""

import base64
import hashlib
import json
import os
from pathlib import Path
from types import SimpleNamespace

import pytest
from test_native_main_capabilities import request as native_request
from test_native_main_capabilities import signed_native_launch
from test_swarm_coordination import claim, queue
from test_swarm_coordination import coordination as coordination_fixture
from test_swarm_delegations import delegated_team as delegated_team_fixture
from test_swarm_provider_generations import prepared

from roami_agent.executors.targets import TargetDirectory
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row
from roami_agent.storage.transcript_repository import message

coordination = coordination_fixture
delegated_team = delegated_team_fixture

ACCOUNT = "123456789"
WINDOW = "2026-12-04T09:00+08:00"
FILES = {
    "draft.md": (b"Roami draft for the isolated run.\n", "text/markdown"),
    "card.png": (
        base64.b64decode(
            "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
        ),
        "image/png",
    ),
}


@pytest.fixture
def delegated_project_id():
    return os.environ.get("ROAMI_APPROVAL_FIXTURE_PROJECT", "project-a")


@pytest.fixture
async def chain(coordination, request, monkeypatch, delegated_project_id):
    runtime, service, team, _, post, actor = coordination
    source = await service.current("alice", team["id"])
    work = (await runtime.swarms.snapshot("alice", team["id"], include_memory=False))["work"][0]
    main = {"id": team["mainConversationId"]}
    native = getattr(request, "param", False)
    if native:

        async def workspace(self, project):
            assert project == delegated_project_id
            return {"directory": "/project"}

        async def prepare(sub, *_):
            assert sub == "prepared"
            return prepared("prepared-main")

        monkeypatch.setattr(TargetDirectory, "project_workspace", workspace)
        monkeypatch.setattr(runtime.main_executions, "executor", SimpleNamespace(command=prepare))
        await runtime.main_executions.configure(
            "alice",
            main["id"],
            {
                "commandKey": "bind-main",
                "projectId": delegated_project_id,
                "expectedGeneration": 0,
                "executor": "claude",
                "model": "free",
                "preparedLaunchKey": "prepared-main",
            },
        )
    await post()
    turn = await claim(runtime, await queue(runtime, team))
    if native:
        await runtime.journal.start(turn)
        _, _, signed = await signed_native_launch(runtime, main, turn)

    def settle(db):
        db.execute("UPDATE tasks SET state='succeeded' WHERE id=?", (actor["taskId"],))
        db.execute(
            "UPDATE task_attempts SET state='succeeded',finished_ms=? WHERE id=?",
            (now_ms(), actor["runId"]),
        )

    await runtime.db.call(settle, write=True)
    files = {
        name: await runtime.artifacts.put(
            "alice",
            body,
            name=name,
            mime_type=mime,
            task_id=actor["taskId"],
            metadata={"kind": "deliverable", "runId": actor["runId"]},
        )
        for name, (body, mime) in FILES.items()
    }

    async def call(name, args, *, mid=None):
        key = identity()
        if native:
            envelope = await runtime.main_capabilities.call(
                name, native_request(signed, args, key), "alice"
            )
            return envelope["result"], envelope
        wire = {"id": key, "function": {"name": name, "arguments": encoded(args)}}
        if mid is None:
            mid = await runtime.db.call(
                lambda db: message(
                    db,
                    turn["conversation_id"],
                    turn["branch_id"],
                    "assistant",
                    {"text": "", "tool_calls": [wire]},
                    turn_id=turn["id"],
                ),
                write=True,
            )
        value = await runtime.gateway.invoke(
            turn,
            mid,
            wire,
            "main",
            {
                "owner": "alice",
                "conversation": team["mainConversationId"],
                "turnId": turn["id"],
                "leaseEpoch": turn["lease_epoch"],
                "originMessageId": source["source_message_id"],
                "toolCallId": key,
            },
        )
        return value, {"role": "tool", "tool_call_id": key, "content": encoded(value)}

    async def approve(operation, *, mid=None, **args):
        value, _ = await call(
            "swarm_action_approval",
            {"swarmId": team["id"], "operation": operation, **args},
            mid=mid,
        )
        return value

    listed, _ = await call("tool_list", {"query": "swarm_action_approval", "limit": 5})
    assert any(item["name"] == "swarm_action_approval" for item in listed["items"])
    business = {"actionKind": "publication", "businessKey": "w13-demo-post"}
    intent = await approve("intent", **business, memberId=work["memberId"])
    assert intent.get("intentId"), intent
    assert await approve("intent", **business, memberId=work["memberId"]) == intent
    freeze = {
        "intentId": intent["intentId"],
        "authorTaskId": actor["taskId"],
        "authorRevision": actor["taskRevision"],
        "authorRunId": actor["runId"],
        "accountIdentity": ACCOUNT,
        "manifest": {
            "files": [
                {"path": name, "artifactId": file["id"], "sha256": file["sha256"]}
                for name, file in files.items()
            ],
            "content": {"body": "draft.md", "image": ["card.png"]},
        },
    }
    version = await approve("version", **freeze)
    assert version.get("versionId"), version
    return runtime, team, turn, files, call, approve, business, freeze, version["versionId"]


async def model_response(runtime, turn, attempt):
    builder = runtime.loop.context
    builder.swarms = None
    builder.remembered = None
    plan, prompt = await builder.build(turn, "Inspect the fixture", [], None)
    await runtime.manifests.record(turn, attempt, "fixture", "0" * 64, plan, [], "main")
    mid = await runtime.journal.start(turn)
    await runtime.journal.finish(turn, mid, "", [], None, attempt, final=False, completion=None)
    return plan, prompt, mid


async def test_action_approval_gateway_checks_reads_image_input_and_frozen_account(
    chain, monkeypatch, delegated_project_id
):
    runtime, team, turn, files, call, approve, business, freeze, version = chain
    assert await approve("version", **freeze) == await approve("version", **freeze)
    assert (await approve("version", **{**freeze, "accountIdentity": "other-account"}))[
        "error"
    ] == ("ACTION_VERSION_CONFLICT")
    review = {"versionId": version, "decision": "approved", "feedback": "Draft and card checked"}
    assert (await approve("review", **review))["error"] == "ACTION_ARTIFACT_READ_REQUIRED"

    path = "artifact://" + files["draft.md"]["id"]
    partial, _ = await call(
        "read", {"path": path, "paginationUnit": "bytes", "offset": 0, "limit": 6}
    )
    assert partial["hasMore"]
    assert (await approve("review", **review))["error"] == "ACTION_ARTIFACT_READ_REQUIRED"
    await call("read", {"path": path, "paginationUnit": "bytes", **partial["nextRead"]})
    image, _ = await call("read", {"path": "artifact://" + files["card.png"]["id"]})
    assert image["artifactImage"]

    _, _, mid = await model_response(runtime, turn, 1)
    assert (await approve("review", mid=mid, **review))["error"] == "ACTION_ARTIFACT_IMAGE_REQUIRED"
    monkeypatch.setitem(runtime.loop.context.settings.route("main").capabilities, "images", True)
    plan, prompt, mid = await model_response(runtime, turn, 2)
    assert [item["artifactId"] for item in plan["imageEvidence"]] == [files["card.png"]["id"]]
    assert prompt[-1]["content"][-1]["type"] == "image_url"
    approved = await approve("review", mid=mid, **review)
    assert approved.get("decision") == "approved", approved
    handoff = {"versionId": version, "accountIdentity": ACCOUNT, "window": WINDOW}
    assert (await approve("handoff", **{**handoff, "accountIdentity": "other-account"}))[
        "error"
    ] == ("ACTION_ACCOUNT_CONFLICT")
    receipt = await approve("handoff", **handoff)
    assert receipt.get("handoffId"), receipt
    assert await approve("handoff", **handoff) == receipt
    revised_manifest = {**freeze["manifest"], "note": "new version after handoff"}
    assert (await approve("version", **{**freeze, "manifest": revised_manifest}))["error"] == (
        "ACTION_HANDOFF_ALREADY_RECORDED"
    )
    assert (await approve("handoff", **{**handoff, "window": "later"}))[
        "error"
    ] == "REQUEST_KEY_CONFLICT"
    assert (await approve("verify", **business))["handoffId"] == receipt["handoffId"]

    recorded = await runtime.db.call(
        lambda db: row(
            db, "SELECT proof_json FROM action_reviews WHERE id=?", (approved["reviewId"],)
        )
    )
    proof = json.loads(recorded["proof_json"])
    assert set(proof) == {file["id"] for file in files.values()}
    assert len(proof[files["draft.md"]["id"]]["reads"]) == 2
    assert proof[files["card.png"]["id"]]["manifestId"]
    if directory := os.environ.get("ROAMI_EVIDENCE_DIR"):
        Path(directory, "host-action-chain.json").write_text(
            json.dumps(
                {
                    "project": delegated_project_id,
                    "team": team["id"],
                    "approval": approved,
                    "proof": proof,
                    "handoff": receipt,
                },
                indent=2,
            )
        )

    _, blob = await runtime.artifacts.verified_path("alice", files["card.png"]["id"])
    blob.unlink()
    assert (await approve("verify", **business))["error"] == "ACTION_ARTIFACT_UNAVAILABLE"
    assert (await approve("handoff", **handoff))["error"] == "ACTION_ARTIFACT_UNAVAILABLE"


async def test_missing_file_blocks_freeze_and_review(chain):
    runtime, _, _, files, _, approve, _, freeze, version = chain
    _, blob = await runtime.artifacts.verified_path("alice", files["draft.md"]["id"])
    blob.unlink()
    assert (await approve("version", **freeze))["error"] == "ACTION_ARTIFACT_UNAVAILABLE"
    review = await approve("review", versionId=version, decision="approved")
    assert review["error"] == "ACTION_ARTIFACT_UNAVAILABLE"


async def test_project_declares_frozen_evidence_for_each_source(chain, monkeypatch):
    runtime, _, turn, files, call, approve, business, freeze, _ = chain
    for name, body, mime in (
        ("source.mp4", b"opaque video fixture", "video/mp4"),
        ("source.wav", b"opaque audio fixture", "audio/wav"),
    ):
        files[name] = await runtime.artifacts.put(
            "alice",
            body,
            name=name,
            mime_type=mime,
            task_id=freeze["authorTaskId"],
            metadata={"kind": "deliverable", "runId": freeze["authorRunId"]},
        )
    manifest = {
        "files": [
            {"path": name, "artifactId": item["id"], "sha256": item["sha256"]}
            for name, item in files.items()
        ],
        "content": {"first": "source.mp4", "second": "source.wav"},
    }

    async def record(evidence):
        return await approve(
            "version", **{**freeze, "manifest": {**manifest, "reviewEvidence": evidence}}
        )

    invalid = await record({"source.mp4": ["outside.png"]})
    assert invalid["error"] == "INVALID_ACTION_REVIEW_EVIDENCE"
    invalid = await record({"source.wav": ["source.wav"]})
    assert invalid["error"] == "INVALID_ACTION_REVIEW_EVIDENCE"
    incomplete = await record({})
    assert (await approve("review", versionId=incomplete["versionId"], decision="approved"))[
        "error"
    ] == "ACTION_ARTIFACT_REVIEW_UNSUPPORTED"

    declared = {"source.mp4": ["card.png"], files["source.wav"]["id"]: ["draft.md"]}
    frozen = await record(declared)
    assert frozen["contentSha256"] != incomplete["contentSha256"]
    review = {"versionId": frozen["versionId"], "decision": "approved"}
    await call("read", {"path": "artifact://" + files["draft.md"]["id"]})
    _, _, mid = await model_response(runtime, turn, 1)
    assert (await approve("review", mid=mid, **review))["error"] == "ACTION_ARTIFACT_IMAGE_REQUIRED"
    await call("read", {"path": "artifact://" + files["card.png"]["id"]})
    monkeypatch.setitem(runtime.loop.context.settings.route("main").capabilities, "images", True)
    _, _, mid = await model_response(runtime, turn, 2)
    approved = await approve("review", mid=mid, **review)
    assert approved["decision"] == "approved"
    recorded = await runtime.db.call(
        lambda db: row(
            db, "SELECT proof_json FROM action_reviews WHERE id=?", (approved["reviewId"],)
        )
    )
    proof = json.loads(recorded["proof_json"])
    for source, evidence in (("source.mp4", "card.png"), ("source.wav", "draft.md")):
        assert proof[files[source]["id"]] == {
            "sha256": files[source]["sha256"],
            "reviewArtifactIds": [files[evidence]["id"]],
        }
    receipt = await approve(
        "handoff", versionId=frozen["versionId"], accountIdentity=ACCOUNT, window=WINDOW
    )
    assert (await approve("verify", **business))["handoffId"] == receipt["handoffId"]
    _, blob = await runtime.artifacts.verified_path("alice", files["draft.md"]["id"])
    blob.unlink()
    assert (await approve("verify", **business))["error"] == "ACTION_ARTIFACT_UNAVAILABLE"


async def test_rejected_review_blocks_handoff(chain):
    _, _, _, _, _, approve, business, _, version = chain
    assert (await approve("verify", **business))["error"] == "ACTION_REVIEW_NOT_APPROVED"
    assert (await approve("review", versionId=version, decision="rejected"))[
        "decision"
    ] == "rejected"
    result = await approve("handoff", versionId=version, accountIdentity=ACCOUNT, window=WINDOW)
    assert result["error"] == "ACTION_REVIEW_NOT_APPROVED"


@pytest.mark.parametrize("chain", [True], indirect=True)
async def test_native_action_approval_requires_exact_bridge_input(chain, monkeypatch):
    runtime, _, _, files, call, approve, _, _, version = chain
    capability_input = {
        "providerId": "provider-claude",
        "promptId": "review-fixture",
        "requestSha256": "a" * 64,
        "capabilities": [],
        "images": [{"sha256": files["card.png"]["sha256"], "mime": "image/png"}],
    }

    async def attest(sub, *_):
        assert sub == "capability-input"
        return capability_input

    monkeypatch.setattr(runtime.main_executions.executor, "command", attest)
    read, receipt = await call("read", {"path": "artifact://" + files["draft.md"]["id"]})
    assert read["textAvailable"]
    image, _ = await call("read", {"path": "artifact://" + files["card.png"]["id"]})
    assert Path(image["viewPath"]).read_bytes() == FILES["card.png"][0]
    review = {"versionId": version, "decision": "approved"}
    assert (await approve("review", **review))["error"] == "ACTION_ARTIFACT_READ_REQUIRED"
    capability_input["capabilities"] = [
        {
            "toolCallId": receipt["toolCallId"],
            "responseSha256": hashlib.sha256(encoded({"data": receipt}).encode()).hexdigest(),
        }
    ]
    approved = await approve("review", **review)
    assert approved.get("decision") == "approved", approved
