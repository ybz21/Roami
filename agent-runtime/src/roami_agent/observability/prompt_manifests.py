import hashlib
import json
import logging

from roami_agent.observability.execution_debug import CONTEXT_FIELDS
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import rows
from roami_agent.storage.swarm_coordination import record_retrieval
from roami_agent.storage.swarm_coordination_results import record_observations

log = logging.getLogger(__name__)


def artifact_read_inputs(prompt):
    inputs = {}
    for message in prompt:
        content = message.get("content")
        call_id = message.get("tool_call_id")
        if message.get("role") != "tool" or not isinstance(content, str) or not call_id:
            continue
        try:
            result = json.loads(content)
        except ValueError:
            continue
        if (
            isinstance(result, dict)
            and result.get("textAvailable") is True
            and result.get("artifact")
        ):
            inputs[call_id] = hashlib.sha256(content.encode()).hexdigest()
    return inputs


def retained_artifact_inputs(db, turn, source_ids, inputs):
    if not inputs or not source_ids:
        return {}
    receipts = {}
    for item in rows(
        db,
        "SELECT m.id,native_content(m.content_json) AS body FROM tool_calls x "
        "JOIN messages m ON m.id=x.result_message_id AND m.turn_id=x.turn_id "
        "WHERE x.turn_id=? AND x.tool_name='artifact_read' AND x.state='succeeded' "
        "AND m.role='tool' AND m.status='completed' AND m.deleted_ms IS NULL "
        "AND m.id IN (SELECT value FROM json_each(?))",
        (turn, encoded(source_ids)),
    ):
        body = json.loads(item["body"])
        text = body.get("text")
        if isinstance(text, str):
            digest = hashlib.sha256(text.encode()).hexdigest()
            if inputs.get(body.get("tool_call_id")) == digest:
                receipts[item["id"]] = digest
    return receipts


class PromptManifests:
    def __init__(self, database):
        self.db = database

    async def record(self, turn, attempt, model_key, wire_hash, plan, catalog, role, *, prompt=()):
        tid = turn["id"]
        step = attempt - 1
        artifact_inputs = artifact_read_inputs(prompt) if role == "main" else {}

        def write(db):
            manifest_id = identity()
            coordination = record_retrieval(db, turn, plan.get("coordinationEvidence"))
            db.execute(
                "INSERT INTO prompt_manifests(id,turn_id,attempt_no,provider_key,model_key,serializer_version,prefix_sha256,snapshot_id,memory_epoch,parts_json,created_ms) "
                "VALUES(?,?,?,?,?,'chat-v1',?,?,?,?,?)",
                (
                    manifest_id,
                    tid,
                    step + 1,
                    plan.get("providerKey", "unidentified"),
                    model_key,
                    wire_hash,
                    plan["snapshotId"],
                    plan.get("memoryEpoch", 1),
                    encoded(
                        {
                            "role": role,
                            "requestBasis": plan.get("requestBasis"),
                            "historyFingerprint": plan.get("historyFingerprint"),
                            "historyView": plan.get("historyView", "full"),
                            "suppressedHistoryCount": len(
                                plan.get("suppressedSourceMessageIds", [])
                            ),
                            "estimatedTokens": plan.get("estimatedTokens"),
                            "modelContext": {key: plan.get(key) for key in CONTEXT_FIELDS},
                            "requestLimits": plan.get("requestLimits"),
                            "executionTiming": plan.get("executionTiming"),
                            "loadedWorkflows": plan.get("loadedWorkflows", []),
                            "availableWorkflows": plan.get("availableWorkflows", []),
                            "sourceMessageIds": plan.get("sourceMessageIds", []),
                            "artifactReadInputs": retained_artifact_inputs(
                                db, tid, plan.get("modelSourceMessageIds", []), artifact_inputs
                            ),
                            "catalogHash": hashlib.sha256(encoded(catalog).encode()).hexdigest(),
                            "modelSettingsHash": plan.get("modelSettingsHash"),
                            "imageEvidence": plan.get("imageEvidence", []),
                            "attachmentEvidence": plan.get("attachmentEvidence", []),
                            "imageError": plan.get("imageError"),
                            "taskEvidence": plan.get("taskEvidence"),
                            "coordinationEvidence": coordination,
                            "executionResultEvidence": plan.get("executionResultEvidence", []),
                            "memoryEvidence": plan.get("memoryEvidence", []),
                            "workingBriefId": plan.get("workingBriefId"),
                            "workingTaskEvidence": plan.get("workingTaskEvidence", []),
                            "timing": plan.get("timing"),
                        }
                    ),
                    now_ms(),
                ),
            )
            record_observations(db, turn, manifest_id, plan.get("executionResultEvidence"))

        await self.db.call(write, write=True)

    async def timing(self, turn, attempt, timing):
        try:
            await self.db.call(
                lambda db: db.execute(
                    "UPDATE prompt_manifests SET parts_json=json_set(parts_json,'$.timing',json(?)) "
                    "WHERE turn_id=? AND attempt_no=?",
                    (encoded(timing), turn["id"], attempt),
                ),
                write=True,
            )
        except Exception:  # noqa: BLE001 - Diagnostics must not change the execution outcome.
            log.warning("Model timing could not be recorded")
