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
from test_swarm_delegations import finish
from test_swarm_provider_generations import prepared

from roami_agent.executors.targets import TargetDirectory
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.action_approval import ActionApprovalLedger
from roami_agent.storage.database import event, row
from roami_agent.storage.task_deliverables import TaskDeliverables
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

    async def call(name, args, *, mid=None, incomplete=False, current_turn=None):
        key = identity()
        if native:
            envelope = await runtime.main_capabilities.call(
                name, native_request(signed, args, key), "alice"
            )
            return envelope["result"], envelope
        wire = {"id": key, "function": {"name": name, "arguments": encoded(args)}}
        current_turn = current_turn or turn
        if mid is None:
            calls = [wire]
            if incomplete:
                calls.append(
                    {"id": "unsettled-call", "function": {"name": "read", "arguments": "{}"}}
                )
            mid = await runtime.db.call(
                lambda db: message(
                    db,
                    current_turn["conversation_id"],
                    current_turn["branch_id"],
                    "assistant",
                    {"text": "", "tool_calls": calls},
                    turn_id=current_turn["id"],
                ),
                write=True,
            )
        value = await runtime.gateway.invoke(
            current_turn,
            mid,
            wire,
            "main",
            {
                "owner": "alice",
                "conversation": team["mainConversationId"],
                "turnId": current_turn["id"],
                "leaseEpoch": current_turn["lease_epoch"],
                "originMessageId": source["source_message_id"],
                "toolCallId": key,
            },
        )
        return value, {"role": "tool", "tool_call_id": key, "content": encoded(value)}

    async def approve(operation, *, mid=None, current_turn=None, **args):
        value, _ = await call(
            "swarm_action_approval",
            {"swarmId": team["id"], "operation": operation, **args},
            mid=mid,
            current_turn=current_turn,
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
    await runtime.manifests.record(
        turn, attempt, "fixture", "0" * 64, plan, [], "main", prompt=prompt
    )
    mid = await runtime.journal.start(turn)
    await runtime.journal.finish(turn, mid, "", [], None, attempt, final=False, completion=None)
    return plan, prompt, mid


async def test_action_approval_gateway_checks_reads_image_input_and_frozen_account(
    chain, coordination, monkeypatch, delegated_project_id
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

    await runtime.db.call(
        lambda db: db.execute("UPDATE messages SET deleted_ms=? WHERE id=?", (now_ms(), mid)),
        write=True,
    )
    assert (await approve("verify", **business))["error"] == "ACTION_REVIEW_SOURCE_UNAVAILABLE"
    assert (await approve("handoff", **handoff))["error"] == "ACTION_REVIEW_SOURCE_UNAVAILABLE"
    assert (await approve("read", **business))["handoff"] == receipt
    await runtime.db.call(
        lambda db: db.execute("UPDATE messages SET deleted_ms=NULL WHERE id=?", (mid,)), write=True
    )

    _, blob = await runtime.artifacts.verified_path("alice", files["card.png"]["id"])
    blob.unlink()
    assert (await approve("verify", **business))["error"] == "ACTION_ARTIFACT_UNAVAILABLE"
    assert (await approve("handoff", **handoff))["error"] == "ACTION_ARTIFACT_UNAVAILABLE"

    await finish(runtime, turn)
    _, _, _, enabled, _, _ = coordination
    later = await claim(
        runtime, await queue(runtime, team, initial_goal_id=enabled["delegationId"])
    )
    rejected = await approve("review", current_turn=later, **{**review, "decision": "rejected"})
    assert rejected["error"] == "ACTION_HANDOFF_ALREADY_RECORDED"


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


async def test_incomplete_tool_batch_cannot_supply_review_text(chain, monkeypatch):
    runtime, _, turn, files, call, approve, _, _, version = chain
    result, _ = await call(
        "read", {"path": "artifact://" + files["draft.md"]["id"]}, incomplete=True
    )
    assert result["textAvailable"]
    await call("read", {"path": "artifact://" + files["card.png"]["id"]})
    monkeypatch.setitem(runtime.loop.context.settings.route("main").capabilities, "images", True)
    plan, prompt, mid = await model_response(runtime, turn, 1)
    assert plan["imageEvidence"]
    assert not any(item["role"] == "tool" and result["text"] in item["content"] for item in prompt)
    review = await approve("review", mid=mid, versionId=version, decision="approved")
    assert review["error"] == "ACTION_ARTIFACT_READ_REQUIRED"


async def test_freeze_rejects_more_images_than_the_model_can_inspect(chain):
    from roami_agent.protocol.image_limits import MAX_CONTEXT_IMAGES

    runtime, _, _, _, _, approve, _, freeze, _ = chain
    manifest = {"files": [], "content": {"images": []}}
    for number in range(MAX_CONTEXT_IMAGES + 1):
        name = f"card-{number}.png"
        ref = await runtime.artifacts.put(
            "alice",
            FILES["card.png"][0],
            name=name,
            mime_type="image/png",
            task_id=freeze["authorTaskId"],
            metadata={"kind": "deliverable", "runId": freeze["authorRunId"]},
        )
        manifest["files"].append({"path": name, "artifactId": ref["id"], "sha256": ref["sha256"]})
        manifest["content"]["images"].append(name)
    rejected = await approve("version", **{**freeze, "manifest": manifest})
    assert rejected["error"] == "ACTION_REVIEW_IMAGE_LIMIT"
    manifest["files"].pop()
    manifest["content"]["images"].pop()
    assert (await approve("version", **{**freeze, "manifest": manifest}))["sequence"] == 2


@pytest.mark.parametrize("source_state", ["current", "legacy", "withdrawn", "withdrawn-legacy"])
async def test_manifest_only_candidate_retains_matching_bytes(
    chain, tmp_path, monkeypatch, source_state
):
    runtime, _, turn, _, _, approve, _, freeze, _ = chain
    who = {
        "taskId": freeze["authorTaskId"],
        "revision": freeze["authorRevision"],
        "runId": freeze["authorRunId"],
    }
    directory = tmp_path / "bundle"
    directory.mkdir()
    content = b"Frozen output\n"
    source = directory / "body.md"
    source.write_bytes(content)
    digest = hashlib.sha256(content).hexdigest()
    declaration = encoded(
        {
            "identity": who,
            "files": [{**who, "path": "body.md", "bytes": len(content), "sha256": digest}],
        }
    )
    manifest = await runtime.artifacts.put(
        "alice",
        declaration.encode(),
        name="manifest.json",
        mime_type="application/json",
        task_id=who["taskId"],
        metadata={
            "kind": "deliverable",
            "runId": who["runId"],
            "sourceFile": str(directory / "manifest.json"),
        },
    )
    await runtime.db.call(
        lambda db: event(
            db,
            turn["conversation_id"],
            "task.workspace_prepared",
            {"workspace": {"directory": str(tmp_path)}},
            key="workspace:" + who["runId"],
            task_id=who["taskId"],
        ),
        write=True,
    )
    request = {
        key: freeze[key] for key in ("intentId", "authorTaskId", "authorRevision", "authorRunId")
    }
    request.update(
        manifestArtifactId=manifest["id"], manifestSha256=manifest["sha256"], paths=["body.md"]
    )
    derived = await runtime.artifacts.put(
        "alice",
        declaration.encode(),
        name="derived.json",
        mime_type="application/json",
        task_id=who["taskId"],
        metadata={
            "kind": "deliverable",
            "runId": who["runId"],
            "sourceFile": str(directory / "derived.json"),
            "sourceEvidence": [{"id": manifest["id"], "sha256": manifest["sha256"]}],
        },
    )
    nested_request = {
        **request,
        "manifestArtifactId": derived["id"],
        "manifestSha256": derived["sha256"],
    }
    assert (await approve("retain", **nested_request))["error"] == "ACTION_MANIFEST_SOURCE_REQUIRED"

    if source_state.startswith("withdrawn"):
        metadata = {"kind": "deliverable", "runId": who["runId"]}
        if source_state == "withdrawn-legacy":
            old_manifest = await runtime.artifacts.put(
                "alice",
                declaration.encode(),
                name="original.json",
                mime_type="application/json",
                task_id=who["taskId"],
                metadata={**metadata, "sourceFile": str(directory / "original.json")},
            )
            metadata["publicationManifestId"] = old_manifest["id"]
        else:
            metadata.update(sourcePath=source.name, sourceFile=str(source))
        withdrawn = await runtime.artifacts.put(
            "alice",
            content,
            name=source.name,
            mime_type="text/markdown",
            task_id=who["taskId"],
            metadata=metadata,
        )
        if source_state == "withdrawn-legacy":
            await runtime.db.call(
                lambda db: ActionApprovalLedger.link_artifact(
                    db,
                    withdrawn["id"],
                    old_manifest["id"],
                    old_manifest["sha256"],
                    source.name,
                    digest,
                    len(content),
                ),
                write=True,
            )
        await runtime.artifacts.delete("alice", withdrawn["id"])
        assert (await approve("retain", **request))["error"] == "ARTIFACT_OUTPUT_REMOVED"
        assert source.read_bytes() == content
        return

    source.write_bytes(b"Edited while waiting")
    assert (await approve("retain", **request))["error"] == "ACTION_SOURCE_CHANGED"
    source.write_bytes(content)
    original = await runtime.artifacts.put(
        "alice",
        content,
        name=source.name,
        mime_type="text/markdown",
        task_id=who["taskId"],
        metadata={
            "kind": "deliverable",
            "runId": who["runId"],
            "sourcePath": source.name,
            "sourceFile": str(source),
        },
    )
    retained = await approve("retain", **request)
    assert retained["files"][0]["sha256"] == digest
    source.unlink()
    assert await approve("retain", **request) == retained
    frozen = await approve(
        "version",
        **{**freeze, "manifest": {"files": retained["files"], "content": {"body": "body.md"}}},
    )
    assert frozen["sequence"] == 2
    child = retained["files"][0]["artifactId"]
    if source_state == "legacy":
        await runtime.db.call(
            lambda db: db.execute(
                "UPDATE artifacts SET metadata_json=json_remove(metadata_json,'$.sourceEvidence') WHERE id=?",
                (child,),
            ),
            write=True,
        )
    verified_path = runtime.artifacts.verified_path

    async def revoke_manifest_after_check(owner, artifact_id):
        verified = await verified_path(owner, artifact_id)
        if artifact_id == child:
            await runtime.db.call(
                lambda db: db.execute(
                    "UPDATE artifacts SET deleted_ms=? WHERE id=?", (now_ms(), manifest["id"])
                ),
                write=True,
            )
        return verified

    monkeypatch.setattr(runtime.artifacts, "verified_path", revoke_manifest_after_check)
    if source_state == "legacy":
        assert (await approve("retain", **request))["error"] == "ACTION_ARTIFACT_UNAVAILABLE"
        await runtime.db.call(
            lambda db: db.execute(
                "UPDATE artifacts SET deleted_ms=NULL WHERE id=?", (manifest["id"],)
            ),
            write=True,
        )
    reviewed = await approve("review", versionId=frozen["versionId"], decision="approved")
    assert reviewed["error"] == "ACTION_ARTIFACT_UNAVAILABLE"
    if source_state == "current":
        delivered = await TaskDeliverables(runtime.artifacts).collect(
            "alice",
            {
                "task": {"id": who["taskId"]},
                "attempts": [
                    {"id": who["runId"], "finishedMs": 1, "result": {"output": f"[正文]({source})"}}
                ],
            },
        )
        assert [item["id"] for item in delivered["artifacts"]] == [original["id"]]


async def test_legacy_release_is_recoverable_without_another_intent(
    chain, coordination, delegated_project_id
):
    runtime, team, turn, _, _, approve, business, freeze, current_version = chain
    _, _, _, enabled, _, _ = coordination
    key = business["businessKey"]

    def seed(db):
        scope = ("project", delegated_project_id)
        member = row(db, "SELECT member_id FROM action_intents WHERE id=?", (freeze["intentId"],))[
            "member_id"
        ]
        legacy_intent = ActionApprovalLedger.record_intent(
            db,
            "alice",
            scope,
            "legacy-kind",
            key,
            swarm=team["id"],
            delegation=enabled["delegationId"],
            member=member,
            turn=turn["id"],
        )
        version = ActionApprovalLedger.record_version(
            db,
            legacy_intent,
            author=freeze["authorTaskId"],
            revision=freeze["authorRevision"],
            run=freeze["authorRunId"],
            manifest={"artifacts": []},
            content_sha256="a" * 64,
            turn=turn["id"],
            account=ACCOUNT,
        )
        mid = message(
            db, turn["conversation_id"], turn["branch_id"], "assistant", {}, turn_id=turn["id"]
        )
        approved = ActionApprovalLedger.record_decision(
            db, version["id"], turn["id"], mid, turn["lease_epoch"], "approved", {}, "Original"
        )
        release = {
            "scope": {
                "projectId": scope[1],
                "swarmId": team["id"],
                "delegationId": enabled["delegationId"],
                "memberId": member,
                "taskId": freeze["authorTaskId"],
            },
            "versionId": version["id"],
            "reviewId": approved,
            "accountId": ACCOUNT,
            "channel": "legacy-kind",
            "businessKey": key,
            "itemId": legacy_intent,
            "manifestSha256": version["manifest_sha256"],
        }
        release_id = hashlib.sha256(encoded(release).encode()).hexdigest()
        receipt = ActionApprovalLedger.record_receipt(
            db,
            "alice",
            "publication-release:" + release_id,
            release,
            lambda: {**release, "kind": "publication_release", "releaseId": release_id},
            scope=scope,
        )
        business = {
            "projectId": scope[1],
            "channel": release["channel"],
            "accountId": ACCOUNT,
            "businessKey": key,
        }
        root_id, attempt_id = identity(), identity()
        attempt = {"attemptId": attempt_id, "context": {"releaseId": release_id}}
        submitted = {"attemptId": attempt_id, "event": {"phase": "post_submit"}}
        for command, fact in (
            (
                "publication-root:" + hashlib.sha256(encoded(business).encode()).hexdigest(),
                {"rootId": root_id, **business},
            ),
            ("publication-attempt:" + root_id, attempt),
            ("publication-post_submit:" + attempt_id, submitted),
        ):
            ActionApprovalLedger.record_receipt(
                db, "alice", command, fact, lambda fact=fact: fact, scope=scope
            )
        reused = ActionApprovalLedger.record_version(
            db,
            legacy_intent,
            author=freeze["authorTaskId"],
            revision=freeze["authorRevision"],
            run=freeze["authorRunId"],
            manifest=freeze["manifest"],
            content_sha256="b" * 64,
            turn=turn["id"],
            account=ACCOUNT,
        )
        handoff = {"handoffId": identity(), "versionId": current_version}
        reused_handoff = {"handoffId": identity(), "versionId": reused["id"]}
        for ident, saved in ((freeze["intentId"], handoff), (legacy_intent, reused_handoff)):
            ActionApprovalLedger.record_receipt(
                db,
                "alice",
                "action-handoff:" + ident,
                saved,
                lambda saved=saved: saved,
                scope=scope,
            )
        return member, legacy_intent, receipt, attempt, submitted, handoff, reused_handoff

    (
        member,
        legacy_intent,
        original,
        attempt,
        submitted,
        handoff,
        reused_handoff,
    ) = await runtime.db.call(seed, write=True)
    recovered = await approve("read", **business, versionId=current_version)
    assert recovered["state"] == "reconciliation_required"
    assert recovered["legacy"][0]["intentId"] == legacy_intent
    assert recovered["legacy"][0]["handoff"] == reused_handoff
    assert recovered["legacy"][0]["releases"] == [
        {"receipt": original, "attempt": attempt, "submitted": submitted}
    ]
    assert recovered["current"]["handoff"] == handoff
    assert recovered["current"]["versions"][0]["manifest"] == freeze["manifest"]
    checked = await approve("verify", **business)
    assert checked["valid"] is False and checked["legacy"] == recovered["legacy"]
    assert (await approve("intent", **business, memberId=member))["error"] == (
        "ACTION_LEGACY_RECONCILIATION_REQUIRED"
    )
    other = {**business, "actionKind": "artifact-signoff"}
    unrelated = await approve("intent", **other, memberId=member)
    assert (await approve("read", **other))["intentId"] == unrelated["intentId"]
    assert (await approve("verify", **other))["error"] == "ACTION_VERSION_NOT_FOUND"
    assert (
        await approve(
            "handoff", versionId=original["versionId"], accountIdentity=ACCOUNT, window=WINDOW
        )
    )["error"] == "ACTION_LEGACY_RECONCILIATION_REQUIRED"


async def test_versionless_draft_is_recoverable_in_current_project(
    chain, coordination, delegated_project_id
):
    runtime, team, turn, _, _, approve, _, freeze, _ = chain
    _, _, _, enabled, _, _ = coordination
    previous_swarm, previous_goal, previous_member = "sw-previous", "old-goal", "old-member"
    business = {"actionKind": "publication", "businessKey": "old-draft"}

    def seed(db):
        scope = ("project", delegated_project_id)
        db.execute(
            "INSERT INTO swarm_groups(id,owner_id,name,conversation_id,goal,target_json,scope_kind,scope_id,created_ms,updated_ms) "
            "SELECT ?,owner_id,'Previous team',conversation_id,goal,target_json,scope_kind,scope_id,created_ms,updated_ms "
            "FROM swarm_groups WHERE id=?",
            (previous_swarm, team["id"]),
        )
        db.execute(
            "INSERT INTO swarm_members(id,swarm_id,name,executor,duty,created_ms) "
            "VALUES(?,?,'Previous member','codex','Produce',1)",
            (previous_member, previous_swarm),
        )
        db.execute(
            "INSERT INTO swarm_goal_delegations(id,swarm_id,revision,source_message_id,source_sha256, "
            "source_quote,source_messages_json,member_ids_json,created_ms) "
            "SELECT ?,?,1,source_message_id,source_sha256,source_quote,source_messages_json,?,created_ms "
            "FROM swarm_goal_delegations WHERE id=?",
            (previous_goal, previous_swarm, encoded([previous_member]), enabled["delegationId"]),
        )
        draft = ActionApprovalLedger.record_intent(
            db,
            "alice",
            scope,
            "legacy-kind",
            business["businessKey"],
            swarm=previous_swarm,
            delegation=previous_goal,
            member=previous_member,
            turn=turn["id"],
        )
        payload = {
            "swarmId": previous_swarm,
            "delegationId": previous_goal,
            "projectId": scope[1],
            "memberId": previous_member,
            "businessKey": business["businessKey"],
            "channel": "legacy-kind",
        }
        ActionApprovalLedger.record_receipt(
            db,
            "alice",
            "publication:item:legacy-kind:old-draft",
            payload,
            lambda: {"id": draft, "state": "draft", "publicationAuthorized": False, **payload},
            swarm_id=previous_swarm,
        )
        existing = ActionApprovalLedger.record_intent(
            db,
            "alice",
            scope,
            business["actionKind"],
            business["businessKey"],
            swarm=previous_swarm,
            delegation=previous_goal,
            member=previous_member,
            turn=turn["id"],
        )
        handoff = {"handoffId": identity()}
        ActionApprovalLedger.record_receipt(
            db,
            "alice",
            "action-handoff:" + existing,
            handoff,
            lambda: handoff,
            scope=scope,
        )
        db.execute("UPDATE swarm_groups SET archived=1 WHERE id=?", (previous_swarm,))
        member = row(db, "SELECT member_id FROM action_intents WHERE id=?", (freeze["intentId"],))
        return draft, member["member_id"], handoff

    draft, current_member, handoff = await runtime.db.call(seed, write=True)
    recovered = await approve("read", **business)
    assert recovered["found"] and recovered["state"] == "reconciliation_required"
    item = recovered["legacy"][0]
    assert (
        item["intentId"],
        item["swarmId"],
        item["memberId"],
        item["versions"],
        item["releases"],
    ) == (draft, previous_swarm, previous_member, [], [])
    assert recovered["current"]["handoff"] == handoff
    assert recovered["current"]["swarmId"] == previous_swarm
    assert (await approve("verify", **business))["legacy"] == recovered["legacy"]
    assert (await approve("intent", **business, memberId=current_member))["error"] == (
        "ACTION_LEGACY_RECONCILIATION_REQUIRED"
    )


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
