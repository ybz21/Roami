"""Advertise the same bounded operations admitted by a real coordination batch."""

from copy import deepcopy
from dataclasses import replace

SWARM_READS = {
    "swarm_status",
    "swarm_member",
    "swarm_inbox_read",
    "swarm_memory_read",
    "swarm_project_context",
    "swarm_connector_batch",
}
SWARM_WRITES = {
    "swarm_goal_wait",
    "swarm_project_review",
    "swarm_goal_checkpoint",
    "swarm_post",
    "swarm_memory_write",
    "swarm_memory_edit",
    "swarm_project_update",
    "swarm_verify",
    "swarm_publication_prepare",
    "swarm_publication_media",
    "swarm_publication_review",
    "swarm_publication_release",
}
COORDINATION_OPERATIONS = (
    SWARM_READS
    | SWARM_WRITES
    | {
        "tool_list",
        "skill_read",
        "file_read",
        "artifact_read",
        "task_status",
        "task_steer",
        "project_okr_context",
        "reply",
        "ask_user",
    }
)


def operation(tool):
    schema = deepcopy(tool.model_schema or tool.schema)
    fields = schema.get("properties", {})
    description = tool.description
    if tool.name == "swarm_project_update":
        fields["operation"]["enum"] = ["record", "review"]
        description = (
            "Record a dated observation or review evidence in this batch's bound project, using "
            "its current revision and validated payload. Read swarm_project_context with view=revision when only the current revision is needed. "
            "The host keeps one review or one manual observation per metric/date in this batch; "
            "retries return the original receipt and changed content conflicts. Connector retries "
            "keep the complete original request including note, source/window, batch ID and revision. "
            "Read swarm_connector_batch first: confirmed is already committed even after revision advances. "
            "Request includeObservations to read back the values from that confirmed batch. "
            "After CONNECTOR_BATCH_REVISION_CONFLICT, read the current revision and retry the same batch "
            "object and ID with only the revision changed. "
            "CONNECTOR_BATCH_ALREADY_CONFIRMED_REQUEST_CONFLICT rejects this request, not the old fact; "
            "read the original receipt and never describe it as discarded. Do not supply operationKey. "
            "Use this operation for those records only. Publication uses separate registered operations."
        )
    elif tool.name == "swarm_memory_write":
        description = (
            "Append only new verified knowledge to this batch's project team memory. Read "
            "swarm_memory_read first; pass its sha256 as expectedSha256. Supply the new paragraph only; "
            "never copy or replace the existing document. The host preserves one stable append "
            "receipt per batch, so a new call or CAS cannot repeat it. Changed content conflicts. "
            "OKR_MEMORY_CAPACITY means the 65536-byte current summary is full: read it again, "
            "use swarm_memory_edit to condense older dated execution details into sourced summaries "
            "while retaining active rules, unresolved claims and evidence links, then append. "
            "The host retains the exact prior document in memory/history/<sha256>.md; do not delete history."
        )
    elif tool.name == "swarm_memory_edit":
        description = (
            "Edit exact unique fragments of this batch's bound project team memory. Read "
            "swarm_memory_read first and pass its current sha256. Supply oldText/newText edits "
            "that do not overlap. The host pins one stable edit identity per batch; same-key "
            "retries return the original receipt and changed edits conflict. Do not supply a "
            "path or operation key. Verify actual memory before claiming the rule changed."
        )
    elif tool.name == "task_steer":
        description = (
            "Continue only a selected original member's existing task. Read its current task_status "
            "first; use that exact revision/run and a bounded assignment under the stored user goal. "
            "The host pins the current identity and preserves the executor, conversation and original "
            "authorization; queue acceptance is not completion."
        )
    elif tool.name == "task_status":
        description = (
            "Read one selected original member's current task/revision/run. For verification, "
            "use its compact reviewEvidence to select retained artifact IDs and fully read those "
            "artifacts in this turn. Use includeResult=true only when the full executor report "
            "or execution receipt is needed. Neither response establishes publication."
        )
    elif tool.name == "swarm_inbox_read":
        description = (
            "Read pending group messages. A coordinated reply may use replyTo only for an entry "
            "with inCurrentBatch=true or canRecoverReply=true. Recovery applies only to the same current "
            "member run from a finished original Main batch. Other entries may inform planning. An inbox read does not "
            "handle a delivery or change its batch."
        )
    elif tool.name == "swarm_post":
        fields["kind"]["enum"] = ["progress", "question", "reply"]
        description = (
            "Post as the original Main in this batch's group. progress is discussion only. "
            "question requires a selected recipientMemberId. For a reply, use replyTo from an "
            "inCurrentBatch=true or canRecoverReply=true entry in swarm_inbox_read. Preserve messageKey through retries. "
            "This does not inject terminal input, "
            "dispatch tasks or create another Main wake."
        )
    return replace(tool, description=description, model_schema=schema)


def model_catalog(catalog, allowed, *, foundations):
    names = allowed | {"read", "bash"} if foundations else allowed
    projected = []
    for wire in catalog:
        name = wire["function"]["name"]
        if name not in names:
            continue
        wire = deepcopy(wire)
        if name == "bash":
            wire["function"]["description"] = (
                "Execute only registered operations admitted for this project's current "
                "coordination batch. Discover exact commands and schemas with tool_list "
                "or scoped Roami help. Shell and unrelated operations are unavailable."
            )
        elif name == "read":
            wire["function"]["description"] += (
                " This batch admits bound-project files, selected task artifacts and Skill "
                "instructions only; reading instructions does not authorize their actions."
            )
        projected.append(wire)
    return projected
