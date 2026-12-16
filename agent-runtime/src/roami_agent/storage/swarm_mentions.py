"""Flexible @mention routing across active members, multi-mentions, and Main fallback."""

import re

from roami_agent.protocol.errors import DomainError

_BOUNDARY_CHARS = set(",.;:!?，。；：！？)）]】》>、/'\"@")
_MAIN_ALIASES = {"leader", "main"}
_ALL_ALIASES = {"all", "everyone", "所有人", "大家", "全体", "全体成员"}


def _is_mention_prefix(text, index):
    if index == 0:
        return True
    prev = text[index - 1]
    return not (prev.isascii() and (prev.isalnum() or prev in {"_", "."}))


def _is_mention_boundary(text, end):
    return end >= len(text) or text[end].isspace() or text[end] in _BOUNDARY_CHARS


def _all_members(info):
    members = list(info.get("members") or [])
    for retired in info.get("retiredMembers") or []:
        if not any(m["id"] == retired["id"] for m in members):
            members.append(retired)
    return members


def _work_for_member(member, works):
    work_id = member.get("workId")
    if not work_id:
        return None
    return next((item for item in works if item["id"] == work_id), None)


def _member_for_work(work, members):
    member_id = work.get("memberId")
    if member_id:
        match = next((m for m in members if m["id"] == member_id), None)
        if match:
            return match
    return next((m for m in members if m.get("workId") == work["id"]), None)


def _candidates(info):
    works = info.get("work") or []
    members = _all_members(info)
    items = []
    seen_work_ids = set()
    for member in members:
        name = member.get("name")
        if not name:
            continue
        work = _work_for_member(member, works)
        if work:
            seen_work_ids.add(work["id"])
        items.append((name, work, member))
    for work in works:
        if work["id"] in seen_work_ids:
            continue
        name = work.get("member_name")
        if name:
            items.append((name, work, _member_for_work(work, members)))
    # Longest names first so "@Content Ops" beats "@Content"; active members beat retired on tie.
    items.sort(
        key=lambda item: (
            len(item[0]),
            1 if (item[2] is None or item[2].get("retiredAtMs") is None) else 0,
        ),
        reverse=True,
    )
    return items


def extract_mentions(text, info):
    """Extract all @mentions anywhere in text, preserving order and deduplicating targets."""
    if not isinstance(text, str) or "@" not in text:
        return {"main": False, "targets": []}
    candidates = _candidates(info)
    targets = []
    seen_keys = set()
    mentions_main = False
    pos = 0
    length = len(text)
    while pos < length:
        idx = text.find("@", pos)
        if idx < 0:
            break
        if not _is_mention_prefix(text, idx):
            pos = idx + 1
            continue
        after_start = idx + 1
        if after_start >= length or text[after_start].isspace():
            pos = after_start
            continue
        after = text[after_start:]
        token_match = re.match(r"^([^\s,.;:!?，。；：！？)）\]】》>、/'\"@]+)", after)
        if token_match and token_match[1].casefold() in _ALL_ALIASES:
            end = after_start + len(token_match[1])
            if _is_mention_boundary(text, end):
                mentions_main = True
                for name, work, member in candidates:
                    if member is not None and (
                        member.get("retiredAtMs") is not None or member.get("intakePaused")
                    ):
                        continue
                    key = (member["id"] if member else None, work["id"] if work else None)
                    if key not in seen_keys:
                        seen_keys.add(key)
                        targets.append({"name": name, "work": work, "member": member})
                pos = end
                continue
        if token_match and token_match[1].casefold() in _MAIN_ALIASES:
            end = after_start + len(token_match[1])
            if _is_mention_boundary(text, end):
                mentions_main = True
                pos = end
                continue
        matched = None
        for name, work, member in candidates:
            end = after_start + len(name)
            if after.startswith(name) and _is_mention_boundary(text, end):
                matched = (name, work, member, end)
                break
        if matched is None:
            after_fold = after.casefold()
            for name, work, member in candidates:
                end = after_start + len(name)
                if after_fold.startswith(name.casefold()) and _is_mention_boundary(text, end):
                    matched = (name, work, member, end)
                    break
        if matched is not None:
            name, work, member, end = matched
            key = (member["id"] if member else None, work["id"] if work else None)
            if key not in seen_keys:
                seen_keys.add(key)
                targets.append({"name": name, "work": work, "member": member})
            pos = end
        else:
            pos = after_start
    return {"main": mentions_main, "targets": targets}


def _find_member(member_id, info):
    member = next((m for m in _all_members(info) if m["id"] == member_id), None)
    if not member:
        raise DomainError("SWARM_MEMBER_NOT_FOUND", 404)
    if member.get("retiredAtMs") is not None:
        raise DomainError("SWARM_MEMBER_RETIRED", 409)
    return member


def _resolved_revision(spec, work):
    explicit = spec.get("taskRevision")
    if explicit is not None:
        return explicit
    if work:
        rev = work.get("task_revision")
        if rev is None:
            rev = work.get("revision")
        if type(rev) is int and rev >= 1:
            return rev
    return None


def resolve_targets(spec, info):
    """Resolve private, explicit, single/multi @mention, or default Main routing."""
    works = info.get("work") or []
    members = _all_members(info)
    explicit_work_id = spec.get("workId")
    explicit_member_id = spec.get("recipientMemberId")

    if spec.get("audience") == "member":
        if not explicit_member_id:
            raise DomainError("INVALID_SWARM_MESSAGE")
        if explicit_work_id and not any(w["id"] == explicit_work_id for w in works):
            raise DomainError("SWARM_MEMBER_TASK_REQUIRED", 409)
        member = _find_member(explicit_member_id, info)
        work = _work_for_member(member, works)
        if explicit_work_id and (not work or explicit_work_id != work["id"]):
            raise DomainError("SWARM_MESSAGE_SCOPE_CONFLICT", 409)
        return {
            "mode": "private",
            "includeMain": False,
            "targets": [
                {
                    "name": member["name"],
                    "member": member,
                    "work": work,
                    "taskRevision": _resolved_revision(spec, work),
                    "explicitWorkId": bool(explicit_work_id),
                    "explicitTaskRevision": spec.get("taskRevision"),
                }
            ],
        }

    if explicit_member_id:
        member = _find_member(explicit_member_id, info)
        work = _work_for_member(member, works)
        if explicit_work_id and (not work or explicit_work_id != work["id"]):
            raise DomainError("SWARM_RECIPIENT_CONFLICT", 409)
        return {
            "mode": "members",
            "includeMain": False,
            "targets": [
                {
                    "name": member["name"],
                    "member": member,
                    "work": work,
                    "taskRevision": _resolved_revision(spec, work),
                    "explicitWorkId": bool(explicit_work_id),
                    "explicitTaskRevision": spec.get("taskRevision"),
                }
            ],
        }

    if explicit_work_id:
        mentions = extract_mentions(spec.get("text", ""), info)
        if mentions["main"] and not mentions["targets"]:
            raise DomainError("SWARM_RECIPIENT_CONFLICT", 409)
        work = next((item for item in works if item["id"] == explicit_work_id), None)
        if not work:
            raise DomainError("SWARM_MEMBER_TASK_REQUIRED", 409)
        member = _member_for_work(work, members)
        if mentions["targets"] and all(
            (t["work"] is None or t["work"]["id"] != explicit_work_id) for t in mentions["targets"]
        ):
            raise DomainError("SWARM_RECIPIENT_CONFLICT", 409)
        return {
            "mode": "members",
            "includeMain": False,
            "targets": [
                {
                    "name": member["name"] if member else work.get("member_name"),
                    "member": member,
                    "work": work,
                    "taskRevision": _resolved_revision(spec, work),
                    "explicitWorkId": True,
                    "explicitTaskRevision": spec.get("taskRevision"),
                }
            ],
        }

    mentions = extract_mentions(spec.get("text", ""), info)
    if mentions["targets"]:
        targets = []
        for entry in mentions["targets"]:
            member, work = entry["member"], entry["work"]
            if member and member.get("retiredAtMs") is not None:
                raise DomainError("SWARM_MEMBER_RETIRED", 409)
            targets.append(
                {
                    "name": entry["name"],
                    "member": member,
                    "work": work,
                    "taskRevision": _resolved_revision(spec, work)
                    if len(mentions["targets"]) == 1
                    else (work.get("task_revision") or work.get("revision") if work else None),
                    "explicitWorkId": False,
                    "explicitTaskRevision": spec.get("taskRevision")
                    if len(mentions["targets"]) == 1
                    else None,
                }
            )
        return {"mode": "members", "includeMain": mentions["main"], "targets": targets}

    return {"mode": "main", "includeMain": True, "targets": []}


def recipient(spec, info):
    """Backwards-compatible single-recipient resolver that auto-fills current task revision."""
    value = dict(spec)
    plan = resolve_targets(value, info)
    if plan["mode"] == "main" or not plan["targets"]:
        return value
    target = plan["targets"][0]
    work, member = target["work"], target["member"]
    if member:
        value["recipientMemberId"] = member["id"]
    if work and work.get("task_id"):
        value["workId"] = work["id"]
        if target["taskRevision"] is not None:
            value["taskRevision"] = target["taskRevision"]
    else:
        value.pop("workId", None)
        value.pop("taskRevision", None)
    return value
