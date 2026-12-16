"""Publish completion activity when a coordination result is routed."""

from roami_agent.conversation.activity_events import activity_event
from roami_agent.storage.swarm_completion_bridge import route as route_result


def route(db, task, run, completion, completion_key):
    return route_result(db, task, run, completion, completion_key, emit_event=activity_event)


def drain_member_inbox(db, task_id):
    from roami_agent.dispatch.swarm_plans import SwarmPlans

    return SwarmPlans.drain_member_inbox_in_transaction(db, task_id)
