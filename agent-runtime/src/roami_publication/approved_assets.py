"""Index approved assets after the producer moves on; physical bytes need separate checks."""

import hashlib
import json

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.serialization import encoded
from roami_agent.spi import ActionApprovalLedger, current_delegation
from roami_publication.publication_media_sources import retained_review_media


def approved_assets(db, owner, scope, version_id, review_id, channel, account):
    goal = current_delegation(db, owner, scope["swarmId"], scope["delegationId"])
    if goal["projectId"] != scope["projectId"] or scope["memberId"] not in json.loads(
        goal["member_ids_json"]
    ):
        raise DomainError("PUBLICATION_PROJECT_SCOPE_CONFLICT", 403)
    version = ActionApprovalLedger.version(db, owner, version_id)
    if not version or any(
        version[key] != scope[name]
        for key, name in [
            ("swarm_id", "swarmId"),
            ("scope_id", "projectId"),
            ("member_id", "memberId"),
            ("delegation_id", "delegationId"),
        ]
    ):
        raise DomainError("PUBLICATION_VERSION_SCOPE_CONFLICT", 403)
    if version["action_kind"] != channel or not account or version["account_identity"] != account:
        raise DomainError("PUBLICATION_ACCOUNT_SCOPE_CONFLICT", 403)
    if ActionApprovalLedger.latest(db, version["item_id"])["id"] != version_id:
        raise DomainError("PUBLICATION_VERSION_SUPERSEDED", 409)
    review = ActionApprovalLedger.latest_decision(db, version_id)
    if not review or review["id"] != review_id or review["decision"] != "approved":
        raise DomainError("PUBLICATION_APPROVAL_REQUIRED", 409)
    if not ActionApprovalLedger.review_visible(db, owner, goal["mainConversationId"], review):
        raise DomainError("PUBLICATION_REVIEW_SOURCE_UNAVAILABLE", 409)
    manifest = json.loads(version["manifest_json"])
    if (
        hashlib.sha256(encoded(manifest).encode()).hexdigest() != version["manifest_sha256"]
        or json.loads(review["proof_json"]).get("manifestSha256") != version["manifest_sha256"]
    ):
        raise DomainError("PUBLICATION_MANIFEST_INTEGRITY_FAILED", 409)
    for item in manifest["artifacts"]:
        available = ActionApprovalLedger.retained_artifact(
            db,
            owner,
            item["id"],
            digest=item["sha256"],
            size=item["sizeBytes"],
            mime=item["mimeType"],
        )
        if not available:
            raise DomainError("PUBLICATION_ARTIFACT_UNAVAILABLE", 409)
    media = retained_review_media(db, owner, version_id, manifest, json.loads(review["proof_json"]))
    return {
        "itemId": version["item_id"],
        "businessKey": version["business_key"],
        "versionId": version_id,
        "reviewId": review_id,
        "manifestSha256": version["manifest_sha256"],
        "manifest": manifest,
        "publicationAuthorized": False,
        **({"reviewMediaArtifacts": media} if media else {}),
    }


def reviewed_candidates(db, owner, project, swarm, delegation):
    recent = []
    before = None
    while len(recent) < 8 and (
        page := ActionApprovalLedger.approved_versions(
            db, owner, ("project", project), swarm, delegation["id"], before=before
        )
    ):
        for item in page:
            if item["action_kind"] not in {"x", "bilibili"} or item["account_identity"] is None:
                continue
            recent.append(
                {
                    "memberId": item["member_id"],
                    "businessKey": item["business_key"],
                    "channel": item["action_kind"],
                    "accountId": item["account_identity"],
                    "taskId": item["author_task_id"],
                    "versionId": item["version_id"],
                    "reviewId": item["review_id"],
                    "reviewedAtMs": item["created_ms"],
                    "proof_json": item["proof_json"],
                }
            )
            if len(recent) == 8:
                break
        before = (page[-1]["created_ms"], page[-1]["position"])
    candidates = []
    for item in recent:
        scope = {
            "projectId": project,
            "swarmId": swarm,
            "delegationId": delegation["id"],
            "memberId": item["memberId"],
        }
        try:
            assets = approved_assets(
                db,
                owner,
                scope,
                item["versionId"],
                item["reviewId"],
                item["channel"],
                item["accountId"],
            )
        except DomainError:
            continue
        proof = json.loads(item.pop("proof_json"))
        candidates.append(
            {
                **scope,
                **item,
                "manifestSha256": assets["manifestSha256"],
                "reviewEvidence": {
                    "nativeFrozenImageInputs": sum(
                        image.get("source") == "claude_model_input"
                        for image in proof.get("images", [])
                    ),
                    "hasVideoOrAudioReview": bool(proof.get("media")),
                },
                "publicationAuthorized": False,
            }
        )
    return candidates
