"""Current original-team authorship for a candidate; this grants no publication rights."""

import json

from roami_agent.protocol.errors import DomainError
from roami_agent.spi import (
    ActionApprovalLedger,
    ScopeAccess,
    current_delegation,
    output_path,
    reported_paths,
)
from roami_publication.publication_review_context import review_turn


def candidate_author(db, binding, scope):
    review_turn(db, binding)
    goal = current_delegation(db, binding["owner"], scope["swarmId"], scope["delegationId"])
    if (
        goal["mainConversationId"] != binding["conversation"]
        or goal["projectId"] != scope["projectId"]
    ):
        raise DomainError("PUBLICATION_PROJECT_SCOPE_CONFLICT", 403)
    if scope["memberId"] not in json.loads(goal["member_ids_json"]):
        raise DomainError("PUBLICATION_AUTHOR_NOT_SELECTED", 403)
    author = ScopeAccess.current_member_result(
        db,
        scope["memberId"],
        scope["swarmId"],
        scope["taskId"],
        binding["owner"],
        binding["conversation"],
        scope["revision"],
        scope["runId"],
    )
    if not author or author["state"] != "succeeded" or author["run_state"] != "succeeded":
        raise DomainError("PUBLICATION_AUTHOR_NOT_CURRENT", 409)
    return {
        "projectId": goal["projectId"],
        "mainConversationId": goal["mainConversationId"],
        "swarmId": scope["swarmId"],
        "delegationId": goal["id"],
        "memberId": scope["memberId"],
        "taskId": author["id"],
        "revision": author["revision"],
        "runId": author["run_id"],
    }


def candidate_artifacts(db, binding, scope, required):
    candidate_author(db, binding, scope)
    if not required or len({item["id"] for item in required}) != len(required):
        raise DomainError("PUBLICATION_ARTIFACTS_REQUIRED", 409)
    attempt = ScopeAccess.run_result(db, scope["runId"])
    execution_result = json.loads(attempt["result_json"] or "{}")
    references = execution_result.get("artifactRefs", [])
    preparation = ScopeAccess.workspace_observation(
        db, "workspace:" + scope["runId"], scope["taskId"]
    )
    workspace = json.loads(preparation["payload_json"]).get("workspace", {}) if preparation else {}
    root = workspace.get("directory")
    reported = set()
    if isinstance(root, str) and root:
        for field in ("summary", "output"):
            for path in reported_paths(execution_result.get(field, ""), root, include_inline=False):
                try:
                    reported.add(str(output_path(root, path)))
                except (TypeError, ValueError):
                    continue
    result = []
    for item in required:
        artifact = ActionApprovalLedger.run_deliverable(
            db, item["id"], binding["owner"], scope["taskId"], item["sha256"], scope["runId"]
        )
        native_reference = artifact and any(
            isinstance(ref, dict)
            and ref.get("id") == artifact["id"]
            and ref.get("sha256") == artifact["sha256"]
            and ref.get("sizeBytes") == artifact["size_bytes"]
            for ref in references
        )
        metadata = json.loads(artifact["metadata_json"]) if artifact else {}
        retained_cli_output = (
            execution_result.get("executor") == "roami-cli"
            and execution_result.get("state") == "succeeded"
            and execution_result.get("inputStopped") is True
            and execution_result.get("outcomeKnown") is True
            and isinstance(metadata.get("sourceFile"), str)
            and metadata["sourceFile"] in reported
        )
        derived = (
            ActionApprovalLedger.linked_source(
                db, artifact["id"], artifact["sha256"], artifact["size_bytes"]
            )
            if artifact
            else None
        )
        if derived:
            # A derived file cannot become its own provenance or another derived manifest.
            parent = ActionApprovalLedger.source_link(db, derived["id"])
            if parent:
                raise DomainError("PUBLICATION_ARTIFACT_NOT_CURRENT", 409)
            candidate_artifacts(db, binding, scope, [derived])
        if not artifact or not (native_reference or retained_cli_output or derived):
            raise DomainError("PUBLICATION_ARTIFACT_NOT_CURRENT", 409)
        result.append(
            {
                "id": artifact["id"],
                "sha256": artifact["sha256"],
                "sizeBytes": artifact["size_bytes"],
                "mimeType": artifact["mime_type"],
            }
        )
    return result
