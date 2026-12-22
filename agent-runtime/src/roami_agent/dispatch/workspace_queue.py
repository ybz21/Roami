"""Directory admission for already resolved task targets, independent of workspace IDs."""

import json
import os


def directory_key(task):
    if task.get("native_binding_json") is not None:
        try:
            binding = json.loads(task["native_binding_json"])
            directory = binding.get("directory") if isinstance(binding, dict) else None
        except (ValueError, TypeError):
            return None
        return (
            ("local", os.path.realpath(directory))
            if isinstance(directory, str) and os.path.isabs(directory)
            else None
        )
    try:
        target = json.loads(task.get("target_json") or "null")
        intent = json.loads(task.get("intent_json") or "{}")
    except (ValueError, TypeError):
        return None
    if not isinstance(target, dict):
        target = intent.get("target", {}) if isinstance(intent, dict) else {}
    if not isinstance(target, dict):
        return None
    workspace = target.get("workspace")
    directory = (
        (workspace.get("directory") if isinstance(workspace, dict) else None)
        or target.get("workdir")
        or target.get("directory")
    )
    node = target.get("nodeId", "local")
    if not isinstance(directory, str) or not os.path.isabs(directory) or not isinstance(node, str):
        return None
    return node, os.path.realpath(directory) if node == "local" else os.path.normpath(directory)


def isolated_new_session_task(task):
    """True when a task allocates a fresh isolated session with no shared directory target."""
    if task.get("native_binding_json") is not None or directory_key(task) is not None:
        return False
    try:
        target = json.loads(task.get("target_json") or "null")
        intent = json.loads(task.get("intent_json") or "{}")
    except (ValueError, TypeError):
        return False
    if not isinstance(target, dict):
        target = intent.get("target", {}) if isinstance(intent, dict) else {}
    if not isinstance(target, dict):
        return False
    return (
        target.get("kind") == "new_session"
        and not target.get("projectId")
        and not target.get("sessionId")
        and not target.get("workspace")
    )


def workspace_block_reason(digest, *, preparing, occupied):
    """Single source of truth for directory admission vs queue diagnosis."""
    if digest and digest in occupied:
        return "workspace_occupied"
    if not digest and occupied:
        return "workspace_occupied"
    if preparing:
        return "workspace_preparing"
    return None


def workspace_activity(running, active):
    current = {}
    for item in running:
        key = directory_key(item)
        if key is not None:
            current[item["id"]] = key
            yield (
                key,
                {
                    "kind": item.get("kind", "task.run"),
                    "aggregateId": item["id"],
                    "conversationId": item.get("conversation_id"),
                },
            )
    for job_id, item in active.items():
        if item.get("kind") == "turn.run" and item.get("native_main"):
            key = item["directory"]
        elif item.get("kind") == "task.run":
            key = current.get(item.get("task")) or item.get("directory")
        else:
            continue
        yield (
            key,
            {
                "jobId": job_id,
                "kind": item["kind"],
                "aggregateId": item["aggregate"],
                "conversationId": item.get("conversation"),
            },
        )


def occupied_directories(running, active):
    occupied = {key for key, _ in workspace_activity(running, active)}
    preparing = None in occupied
    occupied.discard(None)
    return occupied, preparing
