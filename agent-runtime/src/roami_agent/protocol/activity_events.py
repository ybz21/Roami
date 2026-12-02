"""Identify and populate the public snapshot carried by a lifecycle event."""

PROJECTED_ACTIVITY_KINDS = frozenset(
    {
        "tool.started",
        "tool.completed",
        "task.activity",
        "task.accepted",
        "task.preparing",
        "task.started",
        "task.result",
        "task.succeeded",
        "task.failed",
        "task.cancelled",
        "task.interrupted",
        "task.waiting_user",
        "task.cancelling",
        "task.observation_unknown",
        "task.observation_recovered",
        "task.steered",
        "task.steer_cancelled",
    }
)


def activity_event_id(payload):
    return payload.get("activityId") or (
        "tool:" + payload["toolCallId"]
        if payload.get("toolCallId")
        else "task:" + payload["taskId"]
        if payload.get("taskId")
        else None
    )


def activity_event_payload(payload, activity_id, activities):
    activity = next((item for item in activities if item["id"] == activity_id), None)
    return {**payload, "activity": activity} if activity else payload
