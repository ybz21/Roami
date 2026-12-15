"""Reserved leader and exact member mentions preserve managed task routing."""

import re

from roami_agent.protocol.errors import DomainError


def _match_mention(text, info):
    stripped = text.lstrip()
    if not stripped.startswith("@"):
        return None, None
    after = stripped[1:]
    if not after.strip():
        return None, None
    first = re.match(r"^([^\s]+)(?:\s+|$)", after)
    if first and first[1].casefold() in {"leader", "main"}:
        return first[1], None

    # Longest-match across work names and active registered member names (supports spaces).
    candidates = []
    for work in info.get("work") or []:
        name = work.get("member_name")
        if name:
            candidates.append((name, work, None))
    for member in info.get("members") or []:
        if member.get("retiredAtMs") is not None:
            continue
        name = member.get("name")
        if name:
            work = next(
                (item for item in info.get("work") or [] if item["id"] == member.get("workId")),
                None,
            )
            candidates.append((name, work, member))
    candidates.sort(key=lambda item: len(item[0]), reverse=True)
    for name, work, member in candidates:
        if after.startswith(name) and (len(after) == len(name) or after[len(name)].isspace()):
            return name, (work, member)
    return (first[1] if first else after.split()[0]), (None, None)


def recipient(spec, info):
    value = dict(spec)
    explicit_member_id = value.get("recipientMemberId")
    if explicit_member_id:
        members = [m for m in info.get("members") or [] if m.get("retiredAtMs") is None]
        member = next((m for m in members if m["id"] == explicit_member_id), None)
        if not member:
            raise DomainError("SWARM_MEMBER_NOT_FOUND", 404)
        work = (
            next((w for w in info.get("work") or [] if w["id"] == member.get("workId")), None)
            if member.get("workId")
            else None
        )
        if value.get("workId") and (not work or value["workId"] != work["id"]):
            raise DomainError("SWARM_RECIPIENT_CONFLICT", 409)
        if work and work.get("task_id"):
            value["workId"] = work["id"]
            if type(value.get("taskRevision")) is not int or value["taskRevision"] < 1:
                raise DomainError("TASK_REVISION_REQUIRED", 409)
        else:
            value.pop("workId", None)
            value.pop("taskRevision", None)
        return value

    name, matched = _match_mention(value["text"], info)
    if name is None:
        return value
    if name.casefold() in {"leader", "main"}:
        if value.get("workId"):
            raise DomainError("SWARM_RECIPIENT_CONFLICT", 409)
        return value
    work, member = matched
    if not work and not member:
        raise DomainError("SWARM_MEMBER_TASK_REQUIRED", 409)
    if work and work.get("task_id"):
        if value.get("workId") and value["workId"] != work["id"]:
            raise DomainError("SWARM_RECIPIENT_CONFLICT", 409)
        value["workId"] = work["id"]
        if member:
            value["recipientMemberId"] = member["id"]
        if type(value.get("taskRevision")) is not int or value["taskRevision"] < 1:
            raise DomainError("TASK_REVISION_REQUIRED", 409)
        return value
    if member:
        if value.get("workId"):
            raise DomainError("SWARM_RECIPIENT_CONFLICT", 409)
        value["recipientMemberId"] = member["id"]
        value.pop("taskRevision", None)
        return value
    raise DomainError("SWARM_MEMBER_TASK_REQUIRED", 409)
