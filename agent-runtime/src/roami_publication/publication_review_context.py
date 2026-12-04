"""The independent Main's current admitted review, before its decision is frozen."""

import json

from roami_agent.protocol.errors import DomainError
from roami_agent.spi import ActionApprovalLedger, assert_context_admitted, current_delegation


def review_turn(db, binding):
    if (
        binding.get("role") != "main"
        or binding.get("taskId")
        or type(binding.get("leaseEpoch")) is not int
    ):
        raise DomainError("PUBLICATION_MAIN_REQUIRED", 403)
    turn = ActionApprovalLedger.active_review_turn(
        db,
        binding.get("assistantMessageId"),
        binding.get("turnId"),
        binding.get("conversation"),
        binding.get("owner"),
        binding["leaseEpoch"],
    )
    if not turn:
        raise DomainError("PUBLICATION_MAIN_REQUIRED", 403)
    assert_context_admitted(db, turn)
    return turn


def current_goal(db, binding, scope):
    review_turn(db, binding)
    goal = current_delegation(db, binding["owner"], scope["swarmId"], scope["delegationId"])
    if (
        goal["projectId"] != scope["projectId"]
        or goal["mainConversationId"] != binding["conversation"]
    ):
        raise DomainError("PUBLICATION_PROJECT_SCOPE_CONFLICT", 403)
    if scope["memberId"] not in json.loads(goal["member_ids_json"]):
        raise DomainError("PUBLICATION_AUTHOR_NOT_SELECTED", 403)
    return goal
