"""Immutable original-team candidates; freezing content grants no channel access."""

import hashlib
import re

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.spi import ActionApprovalLedger
from roami_publication.publication_author_scope import candidate_artifacts
from roami_publication.publication_review_context import current_goal


def create_item(db, binding, scope, business_key, channel):
    current_goal(db, binding, scope)
    if not isinstance(business_key, str) or not re.fullmatch(r"[a-z][a-z0-9-]{0,99}", business_key):
        raise DomainError("INVALID_PUBLICATION_BUSINESS_KEY")
    if channel not in {"x", "bilibili"}:
        raise DomainError("INVALID_PUBLICATION_CHANNEL")
    payload = {k: scope[k] for k in ["swarmId", "delegationId", "projectId", "memberId"]}
    payload.update(businessKey=business_key, channel=channel)

    def write():
        ident = ActionApprovalLedger.record_intent(
            db,
            binding["owner"],
            ("project", scope["projectId"]),
            channel,
            business_key,
            swarm=scope["swarmId"],
            delegation=scope["delegationId"],
            member=scope["memberId"],
            turn=binding["turnId"],
        )
        return {
            "id": ident,
            **payload,
            "createdMs": now_ms(),
            "state": "draft",
            "publicationAuthorized": False,
        }

    return ActionApprovalLedger.record_receipt(
        db,
        binding["owner"],
        f"publication:item:{channel}:{business_key}",
        payload,
        write,
        swarm_id=scope["swarmId"],
    )


def freeze_version(db, binding, item_id, author, required, content, *, account_identity=None):
    item = ActionApprovalLedger.owned_intent(db, binding["owner"], item_id)
    if not item:
        raise DomainError("PUBLICATION_ITEM_NOT_FOUND", 404)
    scope = {
        "swarmId": item["swarm_id"],
        "delegationId": item["delegation_id"],
        "projectId": item["scope_id"],
        "memberId": item["member_id"],
    }
    current_goal(db, binding, scope)
    if any(author.get(k) != v for k, v in scope.items()):
        raise DomainError("PUBLICATION_PROJECT_SCOPE_CONFLICT", 403)
    if account_identity is not None and (
        not isinstance(account_identity, str)
        or not re.fullmatch(r"[1-9][0-9]{0,29}", account_identity)
    ):
        raise DomainError("INVALID_PUBLICATION_ACCOUNT_ID")
    if (
        not isinstance(content, dict)
        or not content
        or set(content)
        - {"body", "title", "tags", "images", "imageAlts", "video", "audio", "subtitles"}
    ):
        raise DomainError("INVALID_PUBLICATION_CONTENT")
    if "imageAlts" in content and (
        not isinstance(content["imageAlts"], list)
        or not isinstance(content.get("images"), list)
        or not 1 <= len(content["imageAlts"]) <= 20
        or len(content["imageAlts"]) != len(content["images"])
    ):
        raise DomainError("INVALID_PUBLICATION_IMAGE_ALTS")
    artifacts = candidate_artifacts(db, binding, author, required)
    by_id = {a["id"]: a for a in artifacts}
    referenced = []
    for name, value in content.items():
        values = value if name in {"images", "imageAlts"} else [value]
        if (
            not isinstance(values, list)
            or not values
            or any(not isinstance(v, str) or v not in by_id for v in values)
        ):
            raise DomainError("PUBLICATION_ARTIFACTS_REQUIRED", 409)
        for aid in values:
            mime = by_id[aid]["mimeType"]
            expected = (
                "image/"
                if name == "images"
                else "video/"
                if name == "video"
                else "audio/"
                if name == "audio"
                else "text/"
            )
            if not mime.startswith(expected) and not (
                expected == "text/" and mime == "application/json"
            ):
                raise DomainError("PUBLICATION_ARTIFACT_TYPE_CONFLICT", 409)
        referenced.extend(values)
    if set(referenced) != set(by_id) or "body" not in content:
        raise DomainError("PUBLICATION_ARTIFACTS_REQUIRED", 409)
    manifest = {
        "schemaVersion": 1,
        "itemId": item_id,
        "channel": item["action_kind"],
        "accountIdentity": account_identity,
        "author": {k: author[k] for k in [*scope, "taskId", "revision", "runId"]},
        "content": content,
        "artifacts": sorted(artifacts, key=lambda value: value["id"]),
    }
    content_identity = {
        name: [by_id[v]["sha256"] for v in value]
        if isinstance(value, list)
        else by_id[value]["sha256"]
        for name, value in content.items()
    }
    saved = ActionApprovalLedger.record_version(
        db,
        item_id,
        author=author["taskId"],
        revision=author["revision"],
        run=author["runId"],
        manifest=manifest,
        content_sha256=hashlib.sha256(encoded(content_identity).encode()).hexdigest(),
        turn=binding["turnId"],
        account=account_identity,
    )
    return {
        "versionId": saved["id"],
        "sequence": saved["sequence"],
        "manifestSha256": saved["manifest_sha256"],
        "state": "frozen",
        "publicationAuthorized": False,
    }
