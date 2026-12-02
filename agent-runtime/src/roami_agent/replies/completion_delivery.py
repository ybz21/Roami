"""Render a completion with links to artifacts still owned by its task."""

from roami_agent.context.task_evidence import completion_for_reply
from roami_agent.replies.artifact_links import deliverable_links
from roami_agent.storage.turn_journal import completion_artifacts


def render_completion_delivery(db, turn, completion, text):
    references = completion_for_reply(completion or {}).get("result", {}).get("artifactRefs", [])
    if not isinstance(references, list):
        return text
    identifiers = [
        item["id"]
        for item in references[:4]
        if isinstance(item, dict) and isinstance(item.get("id"), str)
    ]
    if not identifiers:
        return text
    artifacts = completion_artifacts(db, turn["owner_id"], completion["taskId"], identifiers)
    return deliverable_links(text, artifacts)
