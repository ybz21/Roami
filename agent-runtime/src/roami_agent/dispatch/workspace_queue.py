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


def workspace_reservations(running, active):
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
    occupied = {key for key, _ in workspace_reservations(running, active)}
    preparing = None in occupied
    occupied.discard(None)
    return occupied, preparing
