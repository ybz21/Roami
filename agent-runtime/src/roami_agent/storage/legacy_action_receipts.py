"""Read pre-upgrade action receipts without reopening their execution."""

import hashlib
import json

from roami_agent.protocol.serialization import encoded
from roami_agent.storage.action_approval import ActionApprovalLedger
from roami_agent.storage.database import rows


def legacy_manifest(manifest):
    return "files" not in manifest and isinstance(manifest.get("artifacts"), list)


def legacy_intents(db, owner, scope, action_kind, business_key, *, swarm):
    return rows(
        db,
        "SELECT i.* FROM action_intents i WHERE i.owner_id=? AND i.scope_kind=? "
        "AND i.scope_id=? AND (i.scope_kind!='' OR i.swarm_id=?) "
        "AND i.business_key=? AND (i.action_kind=? OR ?='publication') "
        "AND (EXISTS (SELECT 1 FROM action_versions v "
        "WHERE v.item_id=i.id AND json_type(v.manifest_json,'$.artifacts')='array' "
        "AND json_type(v.manifest_json,'$.files') IS NULL) OR EXISTS (SELECT 1 FROM swarm_commands c "
        "WHERE c.owner_id=i.owner_id AND c.scope_kind=i.scope_kind AND c.scope_id=i.scope_id "
        "AND c.command_key='publication:item:' || i.action_kind || ':' || i.business_key "
        "AND json_extract(CASE WHEN json_valid(c.receipt_json) THEN c.receipt_json ELSE '{}' END, "
        "'$.id')=i.id)) ORDER BY i.created_ms,i.id",
        (owner, *scope, swarm, business_key, action_kind, action_kind),
    )


def legacy_releases(db, owner, scope, intent):
    receipts = rows(
        db,
        "WITH scoped_receipts AS (SELECT command_key,CASE WHEN json_valid(receipt_json) "
        "THEN receipt_json ELSE '{}' END AS receipt_json FROM swarm_commands "
        "WHERE owner_id=? AND scope_kind=? AND scope_id=? AND command_key GLOB 'publication-release:*') "
        "SELECT c.command_key,c.receipt_json,v.manifest_sha256,v.account_identity "
        "FROM scoped_receipts c JOIN action_versions v "
        "ON v.id=json_extract(c.receipt_json,'$.versionId') AND v.item_id=? "
        "JOIN action_reviews r ON r.id=json_extract(c.receipt_json,'$.reviewId') AND r.version_id=v.id",
        (owner, *scope, intent["id"]),
    )
    releases = []
    for receipt in receipts:
        value = json.loads(receipt["receipt_json"])
        release_id = receipt["command_key"].removeprefix("publication-release:")
        payload = {
            key: item
            for key, item in value.items()
            if key not in {"kind", "releaseId", "publicationAuthorized"}
        }
        saved_scope = value.get("scope")
        if (
            value.get("kind") != "publication_release"
            or value.get("releaseId") != release_id
            or hashlib.sha256(encoded(payload).encode()).hexdigest() != release_id
            or not isinstance(saved_scope, dict)
            or saved_scope.get("projectId") != scope[1]
            or saved_scope.get("swarmId") != intent["swarm_id"]
            or saved_scope.get("delegationId") != intent["delegation_id"]
            or saved_scope.get("memberId") != intent["member_id"]
            or value.get("itemId") != intent["id"]
            or value.get("businessKey") != intent["business_key"]
            or value.get("channel") != intent["action_kind"]
            or value.get("accountId") != receipt["account_identity"]
            or value.get("manifestSha256") != receipt["manifest_sha256"]
        ):
            continue
        release = {"receipt": value}
        root_key = (
            "publication-root:"
            + hashlib.sha256(
                encoded(
                    {
                        "projectId": scope[1],
                        "channel": value["channel"],
                        "accountId": value["accountId"],
                        "businessKey": value["businessKey"],
                    }
                ).encode()
            ).hexdigest()
        )
        root = ActionApprovalLedger.receipt(db, owner, scope, root_key)
        if root and isinstance(root.get("rootId"), str):
            attempt = ActionApprovalLedger.receipt(
                db, owner, scope, "publication-attempt:" + root["rootId"]
            )
            if (
                attempt
                and isinstance(attempt.get("attemptId"), str)
                and attempt.get("context", {}).get("releaseId") == release_id
            ):
                release["attempt"] = attempt
                for name, prefix in (
                    ("submitted", "publication-post_submit:"),
                    ("created", "publication-post_created:"),
                    ("public", "publication-public:"),
                ):
                    fact = ActionApprovalLedger.receipt(
                        db, owner, scope, prefix + attempt["attemptId"]
                    )
                    if fact and fact.get("attemptId") == attempt["attemptId"]:
                        release[name] = fact
        releases.append(release)
    return releases
