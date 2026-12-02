"""Publish completion activity when a coordination result is routed."""

from roami_agent.conversation.activity_events import activity_event
from roami_agent.storage.swarm_completion_bridge import route as route_result


def route(db, task, run, completion, completion_key):
    return route_result(db, task, run, completion, completion_key, emit_event=activity_event)
