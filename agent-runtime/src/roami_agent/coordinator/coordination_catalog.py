"""Advertise the same bounded operations admitted by a real coordination batch."""

from copy import deepcopy
from dataclasses import replace

SWARM_READS = {
    "swarm_status",
    "swarm_member",
    "swarm_chat_read",
    "swarm_inbox_read",
    "swarm_memory_read",
}
SWARM_WRITES = {
    "swarm_action_approval",
    "swarm_goal_wait",
    "swarm_goal_checkpoint",
    "swarm_post",
    "swarm_memory_write",
    "swarm_verify",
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
        "reply",
        "ask_user",
    }
)


def operation(tool):
    schema = deepcopy(tool.model_schema or tool.schema)
    fields = schema.get("properties", {})
    description = tool.description
    if tool.name == "task_steer":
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
            "or execution receipt is needed."
        )
    elif tool.name == "swarm_chat_read":
        description = (
            "Read public group discussion from this batch's bound team. Use after=latestId or "
            "before=oldestId to page. Use swarm_inbox_read to find replies admitted for this batch."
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
                "Execute only registered operations admitted for the team's current "
                "coordination batch. Discover exact commands and schemas with tool_list "
                "or scoped Roami help. Shell and unrelated operations are unavailable."
            )
        elif name == "read":
            wire["function"]["description"] += (
                " This batch admits bound workspace files, selected task artifacts and Skill "
                "instructions only; reading instructions does not authorize their actions."
            )
        projected.append(wire)
    return projected
