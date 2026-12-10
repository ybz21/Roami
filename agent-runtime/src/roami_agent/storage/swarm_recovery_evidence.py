"""Unresolved action and delivery evidence that fences team recovery."""

from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row
from roami_agent.storage.external_action_reconciliation import (
    recover_unsettled_actions,
    unresolved_action_count,
)
from roami_agent.storage.swarm_repository import team_conversations


def pending(db, team, *, reconcile=False):
    conversations = team_conversations(db, team)
    scope = encoded(conversations)
    if reconcile:
        recover_unsettled_actions(db, scope)
    return bool(
        unresolved_action_count(db, team["owner_id"], conversations)
        or row(
            db,
            "SELECT 1 FROM tool_calls x JOIN turns t ON t.id=x.turn_id "
            "WHERE t.conversation_id IN (SELECT value FROM json_each(?)) "
            "AND x.effect='write' AND x.state IN ('running','unknown','planned') "
            "UNION ALL SELECT 1 FROM session_dispatches d "
            "WHERE d.conversation_id IN (SELECT value FROM json_each(?)) "
            "AND (d.delivery_state IN ('unknown','prepared') OR "
            "(d.delivery_state='delivered' AND d.final_status IS NULL)) "
            "UNION ALL SELECT 1 FROM swarm_work_items w JOIN task_attempts a ON a.task_id=w.task_id "
            "WHERE w.swarm_id=? AND (a.state='unknown' OR "
            "json_extract(native_content(a.result_json),'$.outcomeKnown')=0 OR "
            "json_extract(native_content(a.result_json),'$.inputStopped')=0) LIMIT 1",
            (scope, scope, team["id"]),
        )
    )
