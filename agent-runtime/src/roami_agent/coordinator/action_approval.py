"""Bind coordinated action approvals to immutable artifacts and host receipts."""

import hashlib
import json
import re
from pathlib import Path

from roami_agent.coordinator.coordination_policy import SwarmCoordinationPolicy
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity
from roami_agent.protocol.image_limits import MAX_CONTEXT_IMAGES
from roami_agent.protocol.serialization import encoded
from roami_agent.storage import approval_gate
from roami_agent.storage import swarm_goal_pulse as pulse
from roami_agent.storage.action_approval import ActionApprovalLedger
from roami_agent.storage.action_review_evidence import (
    ARTIFACT_IMAGE_TYPES,
    review_evidence,
    supports_direct_review,
)
from roami_agent.storage.action_source_manifest import retain_action_sources
from roami_agent.storage.artifact_source_evidence import retained_sources
from roami_agent.storage.database import row, rows
from roami_agent.storage.legacy_action_receipts import (
    legacy_intents,
    legacy_manifest,
    legacy_releases,
)
from roami_agent.storage.swarm_repository import group

ACTION_KIND = re.compile(r"^[a-z][a-z0-9._-]{0,63}$")
DIGEST = re.compile(r"^[0-9a-f]{64}$")
BUSINESS_KEY = re.compile(r"^[^\x00-\x1f]{1,100}$")


def _context(db, binding):
    batch = SwarmCoordinationPolicy.context(db, binding)
    if batch is None:
        raise DomainError("ACTION_COORDINATION_REQUIRED", 403)
    delegation = batch["delegation"]
    project = delegation.get("projectId")
    if not project:
        raise DomainError("ACTION_PROJECT_REQUIRED", 409)
    assistant = binding.get("assistantMessageId")
    lease = binding.get("leaseEpoch")
    if not ActionApprovalLedger.active_review_turn(
        db, assistant, binding["turnId"], batch["conversation_id"], batch["owner_id"], lease
    ):
        raise DomainError("ACTION_CALL_REQUIRED", 403)
    return {
        "owner": batch["owner_id"],
        "scope": ("project", project),
        "swarm": batch["swarm_id"],
        "conversation": batch["conversation_id"],
        "delegation": delegation,
        "turn": binding["turnId"],
        "assistant": assistant,
        "lease": lease,
    }


def _intent(ctx, value):
    if (
        not value
        or (value["scope_kind"], value["scope_id"]) != ctx["scope"]
        or value["swarm_id"] != ctx["swarm"]
        or value["delegation_id"] != ctx["delegation"]["id"]
    ):
        raise DomainError("ACTION_INTENT_SCOPE_CONFLICT", 403)
    return value


def _member(db, ctx, member_id):
    value = row(
        db,
        "SELECT m.id,m.retired_ms,d.member_ids_json FROM swarm_members m "
        "JOIN swarm_goal_delegations d ON d.swarm_id=m.swarm_id AND d.id=? "
        "WHERE m.id=? AND m.swarm_id=?",
        (ctx["delegation"]["id"], member_id, ctx["swarm"]),
    )
    if (
        not value
        or value["retired_ms"] is not None
        or member_id not in json.loads(value["member_ids_json"])
    ):
        raise DomainError("ACTION_MEMBER_SCOPE_CONFLICT", 403)


def _author(db, ctx, intent, task_id, revision, run_id):
    work = row(
        db,
        "SELECT w.task_id FROM swarm_members m "
        "JOIN swarm_member_work b ON b.member_id=m.id AND b.work_id=m.current_work_id "
        "JOIN swarm_work_items w ON w.id=b.work_id "
        "WHERE m.id=? AND m.swarm_id=? AND m.retired_ms IS NULL",
        (intent["member_id"], ctx["swarm"]),
    )
    task = row(
        db,
        "SELECT id,revision FROM tasks "
        "WHERE id=? AND owner_id=? AND origin_conversation_id=? AND state='succeeded'",
        (task_id, ctx["owner"], ctx["conversation"]),
    )
    attempt = row(
        db,
        "SELECT id,state,finished_ms FROM task_attempts WHERE task_id=? AND task_revision=? "
        "ORDER BY attempt_no DESC LIMIT 1",
        (task_id, revision),
    )
    if (
        not work
        or work["task_id"] != task_id
        or not task
        or task["revision"] != revision
        or not attempt
        or attempt["id"] != run_id
        or attempt["state"] != "succeeded"
        or attempt["finished_ms"] is None
    ):
        raise DomainError("ACTION_AUTHOR_NOT_CURRENT", 409)


def _selection(manifest):
    files = manifest.get("files")
    content = manifest.get("content")
    if (
        not isinstance(files, list)
        or not 1 <= len(files) <= 64
        or not isinstance(content, dict)
        or not content
    ):
        raise DomainError("INVALID_ACTION_MANIFEST", 409)
    lookup, identifiers = {}, set()
    for item in files:
        if not isinstance(item, dict):
            raise DomainError("INVALID_ACTION_MANIFEST", 409)
        path, ident, digest = (item.get(key) for key in ("path", "artifactId", "sha256"))
        if (
            not isinstance(path, str)
            or not path
            or not isinstance(ident, str)
            or not ident
            or not isinstance(digest, str)
            or not DIGEST.fullmatch(digest)
            or path in lookup
            or ident in lookup
            or ident in identifiers
        ):
            raise DomainError("INVALID_ACTION_MANIFEST", 409)
        lookup[path] = lookup[ident] = ident
        identifiers.add(ident)
    selected = set()
    for value in content.values():
        choices = value if isinstance(value, list) else [value]
        if not choices or any(not isinstance(item, str) or item not in lookup for item in choices):
            raise DomainError("ACTION_CONTENT_NOT_FROZEN", 409)
        selected.update(lookup[item] for item in choices)
    declarations = manifest.get("reviewEvidence", {})
    if not isinstance(declarations, dict):
        raise DomainError("INVALID_ACTION_REVIEW_EVIDENCE", 409)
    evidence = {}
    for source, refs in declarations.items():
        source_id = lookup.get(source)
        if (
            source_id not in selected
            or source_id in evidence
            or not isinstance(refs, list)
            or not 1 <= len(refs) <= len(files)
            or any(not isinstance(ref, str) or ref not in lookup for ref in refs)
        ):
            raise DomainError("INVALID_ACTION_REVIEW_EVIDENCE", 409)
        evidence_ids = list(dict.fromkeys(lookup[ref] for ref in refs))
        if source_id in evidence_ids or len(evidence_ids) != len(refs):
            raise DomainError("INVALID_ACTION_REVIEW_EVIDENCE", 409)
        evidence[source_id] = evidence_ids
    return selected, evidence


def _verify_artifacts(db, ctx, version, checked):
    files = json.loads(version["manifest_json"])["files"]
    artifacts = []
    for item in files:
        artifact = ActionApprovalLedger.run_deliverable(
            db,
            item["artifactId"],
            ctx["owner"],
            version["author_task_id"],
            item["sha256"],
            version["author_run_id"],
        )
        if not artifact or checked.get(artifact["id"]) != (
            artifact["sha256"],
            artifact["size_bytes"],
            artifact["mime_type"],
        ):
            raise DomainError("ACTION_ARTIFACT_UNAVAILABLE", 409)
        sources = json.loads(artifact["metadata_json"]).get("sourceEvidence")
        parent = ActionApprovalLedger.source_link(db, artifact["id"])
        try:
            if sources is not None:
                retained_sources(db, ctx["owner"], sources)
            if parent:
                retained_sources(
                    db,
                    ctx["owner"],
                    [{"id": parent["manifest_artifact_id"], "sha256": parent["manifest_sha256"]}],
                )
        except DomainError as error:
            raise DomainError("ACTION_ARTIFACT_UNAVAILABLE", 409) from error
        artifacts.append(artifact)
    return artifacts


def _account(value):
    if not isinstance(value, str) or not value.strip() or len(value) > 200:
        raise DomainError("INVALID_ACTION_ACCOUNT")
    return value


def _receipt(db, ctx, intent):
    return ActionApprovalLedger.receipt(
        db, ctx["owner"], ctx["scope"], "action-handoff:" + intent["id"]
    )


def _legacy_intents(db, ctx, kind, key):
    return legacy_intents(db, ctx["owner"], ctx["scope"], kind, key)


def _legacy_recovery(db, ctx, args):
    candidates = _legacy_intents(db, ctx, args["actionKind"], args["businessKey"])
    return [
        {
            **_intent_view(item),
            "swarmId": item["swarm_id"],
            "delegationId": item["delegation_id"],
            "versions": _versions(db, item, detail_id=args.get("versionId")),
            "handoff": _receipt(db, ctx, item),
            "releases": legacy_releases(db, ctx["owner"], ctx["scope"], item),
        }
        for item in candidates
    ]


def _approved_review(db, ctx, version_id):
    decision = ActionApprovalLedger.latest_decision(db, version_id)
    if not decision or decision["decision"] != "approved":
        raise DomainError("ACTION_REVIEW_NOT_APPROVED", 409)
    if not ActionApprovalLedger.review_visible(db, ctx["owner"], ctx["conversation"], decision):
        raise DomainError("ACTION_REVIEW_SOURCE_UNAVAILABLE", 409)
    return decision


def _review_targets(manifest, artifacts):
    selected, declared = _selection(manifest)
    required = {ident for ident in selected if ident not in declared}
    required.update(ident for ids in declared.values() for ident in ids)
    return [
        item
        for item in artifacts
        if item["id"] in required or item["id"] in selected and supports_direct_review(item)
    ], declared


def record_intent(db, binding, args):
    ctx = _context(db, binding)
    action_kind = args["actionKind"]
    key = args["businessKey"]
    if not ACTION_KIND.fullmatch(action_kind) or not BUSINESS_KEY.fullmatch(key):
        raise DomainError("INVALID_ACTION_INTENT")
    if _legacy_intents(db, ctx, action_kind, key):
        raise DomainError("ACTION_LEGACY_RECONCILIATION_REQUIRED", 409)
    _member(db, ctx, args["memberId"])
    existing = ActionApprovalLedger.intent(
        db, ctx["owner"], ctx["scope"], action_kind, key, swarm=ctx["swarm"]
    )
    if existing:
        if existing["member_id"] != args["memberId"]:
            raise DomainError("ACTION_INTENT_CONFLICT", 409)
        return _intent_view(_intent(ctx, existing))
    ident = ActionApprovalLedger.record_intent(
        db,
        ctx["owner"],
        ctx["scope"],
        action_kind,
        key,
        swarm=ctx["swarm"],
        delegation=ctx["delegation"]["id"],
        member=args["memberId"],
        turn=ctx["turn"],
    )
    return _intent_view(ActionApprovalLedger.owned_intent(db, ctx["owner"], ident))


def _intent_view(value):
    return {
        "intentId": value["id"],
        "actionKind": value["action_kind"],
        "businessKey": value["business_key"],
        "memberId": value["member_id"],
        "createdMs": value["created_ms"],
    }


def record_version(db, binding, args, checked):
    ctx = _context(db, binding)
    intent = _intent(ctx, ActionApprovalLedger.owned_intent(db, ctx["owner"], args["intentId"]))
    if _legacy_intents(db, ctx, intent["action_kind"], intent["business_key"]):
        raise DomainError("ACTION_LEGACY_RECONCILIATION_REQUIRED", 409)
    manifest = args["manifest"]
    _selection(manifest)
    _author(db, ctx, intent, args["authorTaskId"], args["authorRevision"], args["authorRunId"])
    account = _account(args.get("accountIdentity"))
    artifacts = _verify_artifacts(
        db,
        ctx,
        {
            "manifest_json": encoded(manifest),
            "author_task_id": args["authorTaskId"],
            "author_run_id": args["authorRunId"],
        },
        checked,
    )
    if not binding.get("nativeCapabilityCall"):
        targets, _ = _review_targets(manifest, artifacts)
        if sum(item["mime_type"] in ARTIFACT_IMAGE_TYPES for item in targets) > MAX_CONTEXT_IMAGES:
            raise DomainError("ACTION_REVIEW_IMAGE_LIMIT", 409)
    content_sha = encoded(
        {key: manifest[key] for key in ("files", "content", "reviewEvidence") if key in manifest}
    )
    version = ActionApprovalLedger.record_version(
        db,
        intent["id"],
        author=args["authorTaskId"],
        revision=args["authorRevision"],
        run=args["authorRunId"],
        manifest=manifest,
        content_sha256=hashlib.sha256(content_sha.encode()).hexdigest(),
        turn=ctx["turn"],
        account=account,
    )
    if (
        version["author_task_id"],
        version["author_revision"],
        version["author_run_id"],
        version["account_identity"],
    ) != (
        args["authorTaskId"],
        args["authorRevision"],
        args["authorRunId"],
        account,
    ):
        raise DomainError("ACTION_VERSION_CONFLICT", 409)
    if (saved := _receipt(db, ctx, intent)) and saved["versionId"] != version["id"]:
        raise DomainError("ACTION_HANDOFF_ALREADY_RECORDED", 409)
    return {
        "versionId": version["id"],
        "intentId": intent["id"],
        "sequence": version["sequence"],
        "manifestSha256": version["manifest_sha256"],
        "contentSha256": version["content_sha256"],
    }


def record_review(db, binding, args, checked, native_input=None):
    ctx = _context(db, binding)
    version = ActionApprovalLedger.version(db, ctx["owner"], args["versionId"])
    if not version:
        raise DomainError("ACTION_VERSION_NOT_FOUND", 404)
    intent = _intent(ctx, ActionApprovalLedger.owned_intent(db, ctx["owner"], version["item_id"]))
    if legacy_manifest(json.loads(version["manifest_json"])):
        raise DomainError("ACTION_LEGACY_RECONCILIATION_REQUIRED", 409)
    if version["author_task_id"] == binding.get("taskId"):
        raise DomainError("ACTION_SELF_REVIEW_FORBIDDEN", 403)
    decision = args["decision"]
    if decision not in {"approved", "rejected"}:
        raise DomainError("INVALID_ACTION_DECISION")
    proof = {}
    if decision == "approved":
        artifacts = _verify_artifacts(db, ctx, version, checked)
        _current_author(db, ctx, intent, version)
        targets, declared = _review_targets(json.loads(version["manifest_json"]), artifacts)
        by_id = {item["id"]: item for item in artifacts}
        proof = review_evidence(db, ctx, targets, native_input)
        for source_id, evidence_ids in declared.items():
            proof.setdefault(source_id, {"sha256": by_id[source_id]["sha256"]})[
                "reviewArtifactIds"
            ] = evidence_ids
    feedback = args.get("feedback", "")
    if _receipt(db, ctx, intent) and not ActionApprovalLedger.decision(
        db, version["id"], ctx["turn"]
    ):
        raise DomainError("ACTION_HANDOFF_ALREADY_RECORDED", 409)
    ident = ActionApprovalLedger.record_decision(
        db,
        version["id"],
        ctx["turn"],
        ctx["assistant"],
        ctx["lease"],
        decision,
        proof,
        feedback,
    )
    return {
        "reviewId": ident,
        "versionId": version["id"],
        "decision": decision,
        "actionKind": intent["action_kind"],
        "businessKey": intent["business_key"],
    }


def _handoff(db, ctx, args, checked):
    version = ActionApprovalLedger.version(db, ctx["owner"], args["versionId"])
    if not version:
        raise DomainError("ACTION_VERSION_NOT_FOUND", 404)
    intent = _intent(ctx, ActionApprovalLedger.owned_intent(db, ctx["owner"], version["item_id"]))
    if intent["pause_scope_json"] or "approvalExecution" in json.loads(version["manifest_json"]):
        raise DomainError("APPROVAL_GATE_REQUIRED", 409)
    if _legacy_intents(db, ctx, intent["action_kind"], intent["business_key"]):
        raise DomainError("ACTION_LEGACY_RECONCILIATION_REQUIRED", 409)
    latest = ActionApprovalLedger.latest(db, intent["id"])
    if not latest or latest["id"] != version["id"]:
        raise DomainError("ACTION_VERSION_SUPERSEDED", 409)
    decision = _approved_review(db, ctx, version["id"])
    account = _account(args.get("accountIdentity"))
    window = args.get("window")
    if account != version["account_identity"]:
        raise DomainError("ACTION_ACCOUNT_CONFLICT", 409)
    if not isinstance(window, str) or not window.strip() or len(window) > 200:
        raise DomainError("INVALID_ACTION_WINDOW")
    _verify_artifacts(db, ctx, version, checked)
    return intent, version, decision, account, window


def handoff(db, binding, args, checked):
    ctx = _context(db, binding)
    intent, version, decision, account, window = _handoff(db, ctx, args, checked)
    payload = {
        "intentId": intent["id"],
        "versionId": version["id"],
        "reviewId": decision["id"],
        "actionKind": intent["action_kind"],
        "businessKey": intent["business_key"],
        "accountIdentity": account,
        "window": window,
        "manifestSha256": version["manifest_sha256"],
        "contentSha256": version["content_sha256"],
    }

    def write():
        _current_author(db, ctx, intent, version)
        return {"handoffId": identity(), **payload}

    saved = ActionApprovalLedger.record_receipt(
        db, ctx["owner"], "action-handoff:" + intent["id"], payload, write, swarm_id=ctx["swarm"]
    )
    return saved


def _versions(db, intent, *, detail_id=None):
    versions = []
    for item in rows(
        db, "SELECT * FROM action_versions WHERE item_id=? ORDER BY sequence", (intent["id"],)
    ):
        decision = ActionApprovalLedger.latest_decision(db, item["id"])
        version = {
            "versionId": item["id"],
            "sequence": item["sequence"],
            "contentSha256": item["content_sha256"],
            "decision": decision["decision"] if decision else None,
            "reviewId": decision["id"] if decision else None,
        }
        if item["id"] == detail_id:
            version["manifest"] = json.loads(item["manifest_json"])
            version["manifestSha256"] = item["manifest_sha256"]
        versions.append(version)
    return versions


def _read_intent(db, ctx, args, intent):
    return {
        **_intent_view(intent),
        "versions": _versions(db, intent, detail_id=args.get("versionId")),
        "handoff": _receipt(db, ctx, intent),
    }


def read(db, binding, args):
    ctx = _context(db, binding)
    intent = ActionApprovalLedger.intent(
        db, ctx["owner"], ctx["scope"], args["actionKind"], args["businessKey"], swarm=ctx["swarm"]
    )
    if legacy := _legacy_recovery(db, ctx, args):
        result = {"found": True, "state": "reconciliation_required", "legacy": legacy}
        if intent and all(item["intentId"] != intent["id"] for item in legacy):
            result["current"] = {
                **_read_intent(db, ctx, args, intent),
                "swarmId": intent["swarm_id"],
                "delegationId": intent["delegation_id"],
            }
        return result
    if not intent:
        return {"found": False}
    return {"found": True, **_read_intent(db, ctx, args, _intent(ctx, intent))}


def verify_legacy(db, ctx, args):
    if legacy := _legacy_recovery(db, ctx, args):
        return {"valid": False, "state": "reconciliation_required", "legacy": legacy}


def verify(db, binding, args, checked):
    ctx = _context(db, binding)
    if legacy := verify_legacy(db, ctx, args):
        return legacy
    intent = ActionApprovalLedger.intent(
        db, ctx["owner"], ctx["scope"], args["actionKind"], args["businessKey"], swarm=ctx["swarm"]
    )
    if not intent:
        raise DomainError("ACTION_INTENT_NOT_FOUND", 404)
    _intent(ctx, intent)
    latest = ActionApprovalLedger.latest(db, intent["id"])
    if not latest:
        raise DomainError("ACTION_VERSION_NOT_FOUND", 404)
    _verify_artifacts(db, ctx, latest, checked)
    decision = _approved_review(db, ctx, latest["id"])
    saved = _receipt(db, ctx, intent)
    if not saved:
        raise DomainError("ACTION_HANDOFF_REQUIRED", 409)
    if (
        saved.get("versionId") != latest["id"]
        or saved.get("reviewId") != decision["id"]
        or saved.get("contentSha256") != latest["content_sha256"]
        or saved.get("accountIdentity") != latest["account_identity"]
        or saved.get("businessKey") != intent["business_key"]
    ):
        raise DomainError("ACTION_HANDOFF_CONFLICT", 409)
    return {
        "valid": True,
        "intentId": intent["id"],
        "versionId": latest["id"],
        "reviewId": decision["id"],
        "handoffId": saved["handoffId"],
        "contentSha256": latest["content_sha256"],
    }


def _current_author(db, ctx, intent, version):
    _author(
        db,
        ctx,
        intent,
        version["author_task_id"],
        version["author_revision"],
        version["author_run_id"],
    )


def _manifest_for(db, binding, args):
    ctx = _context(db, binding)
    operation = args["operation"]
    if operation == "version":
        intent = ActionApprovalLedger.owned_intent(db, ctx["owner"], args["intentId"])
        _intent(ctx, intent)
        if _legacy_intents(db, ctx, intent["action_kind"], intent["business_key"]):
            raise DomainError("ACTION_LEGACY_RECONCILIATION_REQUIRED", 409)
        _author(db, ctx, intent, args["authorTaskId"], args["authorRevision"], args["authorRunId"])
        return args["manifest"]
    if operation == "verify":
        intent = ActionApprovalLedger.intent(
            db,
            ctx["owner"],
            ctx["scope"],
            args["actionKind"],
            args["businessKey"],
            swarm=ctx["swarm"],
        )
        if not intent:
            raise DomainError("ACTION_INTENT_NOT_FOUND", 404)
        _intent(ctx, intent)
        version = ActionApprovalLedger.latest(db, intent["id"])
    else:
        version = ActionApprovalLedger.version(db, ctx["owner"], args["versionId"])
        if version:
            _intent(ctx, version)
    if not version:
        raise DomainError("ACTION_VERSION_NOT_FOUND", 404)
    manifest = json.loads(version["manifest_json"])
    if legacy_manifest(manifest):
        raise DomainError("ACTION_LEGACY_RECONCILIATION_REQUIRED", 409)
    return manifest


async def retain_sources(artifacts, binding, args):
    identity = {
        "taskId": args["authorTaskId"],
        "revision": args["authorRevision"],
        "runId": args["authorRunId"],
    }
    manifest, digest = args["manifestArtifactId"], args["manifestSha256"]

    def current_source(db):
        ctx = _context(db, binding)
        intent = _intent(ctx, ActionApprovalLedger.owned_intent(db, ctx["owner"], args["intentId"]))
        if _legacy_intents(db, ctx, intent["action_kind"], intent["business_key"]):
            raise DomainError("ACTION_LEGACY_RECONCILIATION_REQUIRED", 409)
        _author(db, ctx, intent, identity["taskId"], identity["revision"], identity["runId"])
        reference = ActionApprovalLedger.run_deliverable(
            db, manifest, ctx["owner"], identity["taskId"], digest, identity["runId"]
        )
        if not reference:
            raise DomainError("ACTION_ARTIFACT_UNAVAILABLE", 409)
        metadata = json.loads(reference["metadata_json"])
        if metadata.get("sourceEvidence") is not None or ActionApprovalLedger.source_link(
            db, manifest
        ):
            raise DomainError("ACTION_MANIFEST_SOURCE_REQUIRED", 409)
        source = metadata.get("sourceFile")
        workspace = row(
            db,
            "SELECT json_extract(payload_json,'$.workspace.directory') AS root FROM events "
            "WHERE event_key=? AND task_id=?",
            ("workspace:" + identity["runId"], identity["taskId"]),
        )
        root = workspace["root"] if workspace else None
        if (
            not isinstance(root, str)
            or not Path(root).is_absolute()
            or not isinstance(source, str)
            or not Path(source).is_relative_to(root)
        ):
            raise DomainError("ACTION_MANIFEST_SOURCE_REQUIRED", 409)
        return reference, root, source

    return await retain_action_sources(
        artifacts, binding["owner"], identity, manifest, args["paths"], current_source
    )


def _approved_adapter(db, binding, args, checked, adapters):
    ctx = _context(db, binding)
    version = ActionApprovalLedger.version(db, ctx["owner"], args["versionId"])
    if not version:
        raise DomainError("ACTION_VERSION_NOT_FOUND", 404)
    intent = _intent(ctx, ActionApprovalLedger.owned_intent(db, ctx["owner"], version["item_id"]))
    _current_author(db, ctx, intent, version)
    _approved_review(db, ctx, version["id"])
    _verify_artifacts(db, ctx, version, checked)
    execution = json.loads(version["manifest_json"]).get("approvalExecution")
    name = execution.get("adapter") if isinstance(execution, dict) else None
    adapter = adapters.get(name) if isinstance(name, str) else None
    arguments = execution.get("arguments") if adapter else None
    if not isinstance(arguments, dict):
        raise DomainError("APPROVAL_ADAPTER_UNAVAILABLE", 409)
    adapter.validate(arguments)
    if args["operation"] == "request":
        card = approval_gate.request(db, ctx["owner"], ctx["swarm"], version)
        pulse.refresh_approval_state(db, group(db, ctx["owner"], ctx["swarm"]))
        return card
    key = approval_gate.submit(
        db,
        ctx["owner"],
        ctx["swarm"],
        intent["id"],
        version["id"],
        turn_id=ctx["turn"],
        tool_call_id=binding.get("approvalToolCallId"),
    )
    return (
        adapter,
        arguments,
        {
            "owner": ctx["owner"],
            "intentId": intent["id"],
            "baseVersionId": version["id"],
            "manifestSha256": version["manifest_sha256"],
            "taskRevision": version["author_revision"],
            "idempotencyKey": key,
            "runId": ctx["turn"],
        },
    )


async def coordinated_action_approval(artifacts, binding, args, native_review_input, adapters=None):
    operation = args["operation"]
    required = {
        "intent": ("actionKind", "businessKey", "memberId"),
        "retain": (
            "intentId",
            "authorTaskId",
            "authorRevision",
            "authorRunId",
            "manifestArtifactId",
            "manifestSha256",
            "paths",
        ),
        "version": ("intentId", "authorTaskId", "authorRevision", "authorRunId", "manifest"),
        "review": ("versionId", "decision"),
        "handoff": ("versionId",),
        "read": ("actionKind", "businessKey"),
        "verify": ("actionKind", "businessKey"),
        "request": ("versionId",),
        "execute": ("versionId",),
    }
    if operation not in required or any(key not in args for key in required[operation]):
        raise DomainError("INVALID_ACTION_OPERATION")
    if operation == "retain":
        return await retain_sources(artifacts, binding, args)
    if operation in {"intent", "read"}:
        handler = record_intent if operation == "intent" else read
        return await artifacts.db.call(
            lambda db: handler(db, binding, args), write=operation == "intent"
        )
    if operation == "review" and args["decision"] == "rejected":
        return await artifacts.db.call(lambda db: record_review(db, binding, args, {}), write=True)
    if operation == "verify":
        legacy = await artifacts.db.call(lambda db: verify_legacy(db, _context(db, binding), args))
        if legacy:
            return legacy
    manifest = await artifacts.db.call(lambda db: _manifest_for(db, binding, args))
    _selection(manifest)
    checked = {}
    for item in manifest["files"]:
        try:
            reference, _ = await artifacts.verified_path(binding["owner"], item["artifactId"])
        except (DomainError, OSError):
            raise DomainError("ACTION_ARTIFACT_UNAVAILABLE", 409) from None
        if reference["sha256"] != item["sha256"]:
            raise DomainError("ACTION_ARTIFACT_UNAVAILABLE", 409)
        checked[reference["id"]] = (
            reference["sha256"],
            reference["sizeBytes"],
            reference["mimeType"],
        )
    if operation in {"request", "execute"}:
        admitted = await artifacts.db.call(
            lambda db: _approved_adapter(db, binding, args, checked, adapters or {}), write=True
        )
        if operation == "request":
            return admitted
        adapter, arguments, action = admitted
        result = await adapter.handler(arguments, action)
        if isinstance(result, dict) and (
            result.get("success") is True
            and result.get("acceptedOnly") is not True
            and isinstance(result.get("receiptId"), str)
            and result["receiptId"].strip()
        ):
            return result
        return {**(result if isinstance(result, dict) else {}), "outcomeKnown": False}
    if operation == "review":
        native_input = None
        if args["decision"] == "approved" and binding.get("nativeCapabilityCall"):
            native_input = await native_review_input(binding)
        return await artifacts.db.call(
            lambda db: record_review(db, binding, args, checked, native_input), write=True
        )
    handler = {
        "version": record_version,
        "handoff": handoff,
        "verify": verify,
    }[operation]
    return await artifacts.db.call(
        lambda db: handler(db, binding, args, checked), write=operation != "verify"
    )
