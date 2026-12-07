"""Own the team's calendar configuration and durable occurrence ledger."""

import hashlib
import json
import re
from dataclasses import dataclass
from datetime import UTC, datetime, time, timedelta
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage import swarm_goal_pulse as pulse
from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_delegations import current_delegation
from roami_agent.storage.swarm_goal_checkpoint import goal_completed
from roami_agent.storage.swarm_repository import group
from roami_agent.storage.swarm_work_pause import active_pause

DEFAULT_ZONE = "Asia/Shanghai"
MIN_INTERVAL_MS = 60_000
MAX_INTERVAL_MS = 86_400_000
NATIVE_KIND = "native_schedule"
SOURCE_KIND = "native_goal_schedule"
WEEK = tuple(range(1, 8))
SLOT_ID = re.compile(r"[a-z][a-z0-9-]{0,39}")
DAILY_AT = re.compile(r"(?:[01][0-9]|2[0-3]):[0-5][0-9]")


def require(valid):
    if not valid:
        raise DomainError("INVALID_SWARM_SCHEDULE")


def timezone(name):
    try:
        return ZoneInfo(name)
    except (ZoneInfoNotFoundError, TypeError, ValueError):
        raise DomainError("INVALID_SWARM_SCHEDULE") from None


def valid_time(value):
    return isinstance(value, str) and DAILY_AT.fullmatch(value) is not None


def normalize_slot(value):
    require(
        isinstance(value, dict)
        and value.keys() <= {"slot", "dailyAt", "weekdays", "label", "guidance"}
    )
    slot, daily_at = value.get("slot"), value.get("dailyAt")
    require(isinstance(slot, str) and SLOT_ID.fullmatch(slot) and valid_time(daily_at))
    weekdays = value.get("weekdays", list(WEEK))
    require(
        isinstance(weekdays, list)
        and weekdays
        and all(type(day) is int and day in WEEK for day in weekdays)
    )
    result = {"slot": slot, "dailyAt": daily_at, "weekdays": sorted(set(weekdays))}
    for field, limit in (("label", 80), ("guidance", 1000)):
        if field in value:
            content = value[field]
            require(isinstance(content, str) and len(content) <= limit)
            if content.strip():
                result[field] = content.strip()
    return result


def normalize(payload):
    require(
        payload.keys()
        <= {"enabled", "timezone", "pulseIntervalMs", "slots", "quietHours", "expectedConfigEpoch"}
    )
    enabled = payload.get("enabled", False)
    name = payload.get("timezone", DEFAULT_ZONE)
    zone = timezone(name)
    interval = payload.get("pulseIntervalMs", pulse.DEFAULT_INTERVAL_MS)
    raw_slots = payload.get("slots", [])
    quiet = payload.get("quietHours")
    require(
        type(enabled) is bool
        and type(interval) is int
        and MIN_INTERVAL_MS <= interval <= MAX_INTERVAL_MS
    )
    require(isinstance(raw_slots, list) and len(raw_slots) <= 24 and (not enabled or raw_slots))
    slots = sorted(
        (normalize_slot(value) for value in raw_slots), key=lambda s: (s["dailyAt"], s["slot"])
    )
    require(len({value["slot"] for value in slots}) == len(slots))
    if quiet is not None:
        require(
            isinstance(quiet, dict)
            and quiet.keys() == {"start", "end"}
            and valid_time(quiet["start"])
            and valid_time(quiet["end"])
            and quiet["start"] != quiet["end"]
        )
    if enabled:
        require(any(not is_quiet(value["dailyAt"], quiet) for value in slots))
    return enabled, zone, interval, slots, quiet


def is_quiet(daily_at, quiet):
    if quiet is None:
        return False
    start, end = quiet["start"], quiet["end"]
    return start <= daily_at < end if start < end else daily_at >= start or daily_at < end


@dataclass(frozen=True)
class Occurrence:
    scheduled_ms: int
    slot: str
    local_date: str
    scheduled_at: str


def local_time(stamp, zone):
    return datetime.fromtimestamp(stamp / 1000, UTC).astimezone(zone)


def day_occurrences(day, slots, zone):
    result = []
    for value in slots:
        if day.isoweekday() not in value["weekdays"]:
            continue
        local = datetime.combine(day, time.fromisoformat(value["dailyAt"]), zone)
        utc = local.astimezone(UTC)
        # A nonexistent wall time cannot round-trip. Ambiguous times use fold=0.
        if utc.astimezone(zone).replace(tzinfo=None) != local.replace(tzinfo=None):
            continue
        result.append(
            Occurrence(
                int(utc.timestamp() * 1000), value["slot"], day.isoformat(), value["dailyAt"]
            )
        )
    return sorted(result, key=lambda item: (item.scheduled_ms, item.slot))


def next_occurrence(slots, zone, quiet, after_ms):
    eligible = [value for value in slots if not is_quiet(value["dailyAt"], quiet)]
    require(eligible)
    start = local_time(after_ms, zone).date()
    # The second week covers a weekly slot skipped by a clock change.
    for offset in range(15):
        future = [
            item
            for item in day_occurrences(start + timedelta(days=offset), eligible, zone)
            if item.scheduled_ms > after_ms
        ]
        if future:
            due = future[0].scheduled_ms
            return max(
                (item for item in future if item.scheduled_ms == due), key=lambda item: item.slot
            )
    raise DomainError("INVALID_SWARM_SCHEDULE")


def elapsed(slots, zone, cursor, stamp):
    day = local_time(cursor, zone).date()
    through = local_time(stamp, zone).date()
    while day <= through:
        for item in day_occurrences(day, slots, zone):
            if cursor < item.scheduled_ms <= stamp:
                yield item
        day += timedelta(days=1)


def config_row(db, swarm_id):
    return row(db, "SELECT * FROM swarm_goal_schedules WHERE swarm_id=?", (swarm_id,))


def pulse_interval(db, swarm_id):
    saved = config_row(db, swarm_id)
    return saved["pulse_interval_ms"] if saved else pulse.DEFAULT_INTERVAL_MS


def summary(db, swarm_id):
    saved = config_row(db, swarm_id) or {}
    slots = json.loads(saved.get("slots_json", "[]"))
    return {
        "enabled": bool(saved.get("enabled")),
        "timezone": saved.get("timezone", DEFAULT_ZONE),
        "pulseIntervalMs": saved.get("pulse_interval_ms", pulse.DEFAULT_INTERVAL_MS),
        "slotsCount": len(slots),
        "slots": slots,
        "quietHours": json.loads(saved.get("quiet_hours_json") or "null"),
        "nextSlot": saved.get("next_slot"),
        "nextDueMs": saved.get("next_due_ms"),
        "lastFiredMs": saved.get("last_fired_ms"),
        "lastFiredSlot": saved.get("last_fired_slot"),
        "lastOutcome": saved.get("last_outcome"),
        "configEpoch": saved.get("config_epoch", 0),
    }


def view(db, owner, swarm_id):
    group(db, owner, swarm_id)
    recent = rows(
        db,
        "SELECT config_epoch AS configEpoch,slot_id AS slot,local_date AS localDate,"
        "scheduled_ms AS scheduledMs,outcome,job_id AS jobId,detail_json,created_ms AS createdMs "
        "FROM swarm_schedule_occurrences WHERE swarm_id=? ORDER BY created_ms DESC,id DESC LIMIT 10",
        (swarm_id,),
    )
    for item in recent:
        item["detail"] = json.loads(item.pop("detail_json"))
    return {**summary(db, swarm_id), "recent": recent}


def save(db, owner, swarm_id, payload, *, stamp=None):
    team = group(db, owner, swarm_id)
    if team["archived"]:
        raise DomainError("SWARM_SCHEDULE_ARCHIVED", 409)
    enabled, zone, interval, slots, quiet = normalize(payload)
    previous = config_row(db, swarm_id)
    epoch = previous["config_epoch"] if previous else 0
    if "expectedConfigEpoch" in payload:
        expected = payload["expectedConfigEpoch"]
        require(type(expected) is int and expected >= 0)
        if expected != epoch:
            raise DomainError("SWARM_SCHEDULE_REVISION_CHANGED", 409)
    stamp = now_ms() if stamp is None else stamp
    upcoming = next_occurrence(slots, zone, quiet, stamp) if enabled else None
    db.execute(
        "INSERT INTO swarm_goal_schedules(swarm_id,enabled,timezone,pulse_interval_ms,slots_json,"
        "quiet_hours_json,config_epoch,cursor_ms,next_due_ms,next_slot,updated_ms) VALUES(?,?,?,?,?,?,?,?,?,?,?) "
        "ON CONFLICT(swarm_id) DO UPDATE SET enabled=excluded.enabled,timezone=excluded.timezone,"
        "pulse_interval_ms=excluded.pulse_interval_ms,slots_json=excluded.slots_json,"
        "quiet_hours_json=excluded.quiet_hours_json,config_epoch=excluded.config_epoch,"
        "cursor_ms=excluded.cursor_ms,next_due_ms=excluded.next_due_ms,next_slot=excluded.next_slot,"
        "updated_ms=excluded.updated_ms",
        (
            swarm_id,
            enabled,
            zone.key,
            interval,
            encoded(slots),
            encoded(quiet) if quiet else None,
            epoch + 1,
            stamp,
            upcoming.scheduled_ms if upcoming else None,
            upcoming.slot if upcoming else None,
            stamp,
        ),
    )
    for goal in rows(
        db,
        "SELECT p.delegation_id FROM swarm_goal_pulse p JOIN swarm_goal_delegations d ON d.id=p.delegation_id "
        "WHERE p.swarm_id=? AND p.next_due_ms IS NOT NULL AND d.revoked_ms IS NULL AND p.pulse_interval_ms!=?",
        (swarm_id, interval),
    ):
        pulse.configure(db, swarm_id, goal["delegation_id"], interval, stamp=stamp)
    return view(db, owner, swarm_id)


@dataclass(frozen=True)
class NativeScheduleTrigger:
    swarm_id: str
    delegation_id: str
    config_epoch: int
    timezone: str
    occurrence: Occurrence

    def marker(self):
        return {
            "kind": NATIVE_KIND,
            "delegationId": self.delegation_id,
            "swarmId": self.swarm_id,
            "slot": self.occurrence.slot,
            "date": self.occurrence.local_date,
            "timezone": self.timezone,
            "scheduledAt": self.occurrence.scheduled_at,
            "configEpoch": self.config_epoch,
        }


def record(db, saved, item, outcome, stamp, *, job_id=None, delegation_id=None):
    detail = {"timezone": saved["timezone"], "scheduledAt": item.scheduled_at}
    if delegation_id:
        detail["delegationId"] = delegation_id
    db.execute(
        "INSERT INTO swarm_schedule_occurrences(swarm_id,config_epoch,slot_id,local_date,scheduled_ms,"
        "outcome,job_id,detail_json,created_ms) VALUES(?,?,?,?,?,?,?,?,?) "
        "ON CONFLICT(swarm_id,config_epoch,slot_id,local_date) DO NOTHING",
        (
            saved["swarm_id"],
            saved["config_epoch"],
            item.slot,
            item.local_date,
            item.scheduled_ms,
            outcome,
            job_id,
            encoded(detail),
            stamp,
        ),
    )


def admission_outcome(db, team, quiet, item):
    sid, owner = team["id"], team["owner_id"]
    if is_quiet(item.scheduled_at, quiet):
        return "quiet_hours", None
    if team["archived"]:
        return "archived", None
    if team["paused"] or active_pause(db, sid):
        return "paused", None
    try:
        goal = current_delegation(db, owner, sid)
    except DomainError as exc:
        if exc.status >= 500:
            raise
        return "no_delegation", None
    if goal_completed(db, owner, goal):
        return "goal_completed", None
    if pulse.breaker_open(db, goal["id"]):
        return "breaker_open", None
    return "queued", goal["id"]


def queue_due(db, stamp):
    from roami_agent.storage.swarm_schedule_trigger import queue

    queued = 0
    for saved in rows(
        db,
        "SELECT * FROM swarm_goal_schedules WHERE enabled=1 AND next_due_ms IS NOT NULL "
        "AND next_due_ms<=? ORDER BY next_due_ms,swarm_id LIMIT 100",
        (stamp,),
    ):
        sid = saved["swarm_id"]
        slots = json.loads(saved["slots_json"])
        zone = timezone(saved["timezone"])
        quiet = json.loads(saved["quiet_hours_json"] or "null")
        latest = None
        for item in elapsed(slots, zone, saved["cursor_ms"], stamp):
            if latest is not None:
                record(db, saved, latest, "coalesced", stamp)
            latest = item
        upcoming = next_occurrence(slots, zone, quiet, stamp)
        outcome, job_id = saved["last_outcome"], None
        if latest is not None:
            team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (sid,))
            outcome, delegation_id = admission_outcome(db, team, quiet, latest)
            if delegation_id:
                trigger = NativeScheduleTrigger(
                    sid, delegation_id, saved["config_epoch"], zone.key, latest
                )
                job_id = queue(db, team["owner_id"], sid, delegation_id, trigger, stamp=stamp)[
                    "jobId"
                ]
                queued += 1
            record(db, saved, latest, outcome, stamp, job_id=job_id, delegation_id=delegation_id)
        db.execute(
            "UPDATE swarm_goal_schedules SET cursor_ms=?,next_due_ms=?,next_slot=?,"
            "last_fired_ms=?,last_fired_slot=?,last_outcome=?,updated_ms=? "
            "WHERE swarm_id=? AND config_epoch=?",
            (
                stamp,
                upcoming.scheduled_ms,
                upcoming.slot,
                latest.scheduled_ms if latest else saved["last_fired_ms"],
                latest.slot if latest else saved["last_fired_slot"],
                outcome,
                stamp,
                sid,
                saved["config_epoch"],
            ),
        )
    return queued


def trigger_check(db, marker, team, goal, stamp):
    if marker["date"] != local_time(stamp, timezone(marker["timezone"])).date().isoformat():
        return "expired_schedule_date"
    saved = config_row(db, team["id"])
    if not saved or not saved["enabled"] or saved["config_epoch"] != marker["configEpoch"]:
        return "schedule_changed"
    if team["paused"] or active_pause(db, team["id"]):
        return "paused"
    if goal_completed(db, team["owner_id"], goal):
        return "goal_completed"
    if pulse.breaker_open(db, goal["id"]):
        return "SWARM_CIRCUIT_OPEN"
    return None


def trigger_focus(db, marker):
    saved = config_row(db, marker["swarmId"])
    if saved and saved["config_epoch"] == marker["configEpoch"]:
        for slot in json.loads(saved["slots_json"]):
            if slot["slot"] == marker["slot"]:
                return {k: slot[k] for k in ("label", "guidance") if k in slot}
    return {}


def schedule_evidence(db, scope, stamp, *, include_receipt=False):
    saved = config_row(db, scope["swarmId"])
    if not saved or not saved["enabled"]:
        return None
    team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (scope["swarmId"],))
    if team["archived"] or team["paused"] or active_pause(db, team["id"]):
        raise DomainError("GOAL_SCHEDULE_UNAVAILABLE", 503)
    due = saved["next_due_ms"]
    if due is None or due <= stamp:
        raise DomainError("GOAL_SCHEDULE_NOT_FUTURE", 409)
    digest = hashlib.sha256(
        encoded(
            {
                key: saved[key]
                for key in ("timezone", "pulse_interval_ms", "slots_json", "quiet_hours_json")
            }
        ).encode()
    ).hexdigest()
    evidence = {
        "kind": SOURCE_KIND,
        **scope,
        "timezone": saved["timezone"],
        "slot": saved["next_slot"],
        "nextDueMs": due,
        "nextRunAt": local_time(due, timezone(saved["timezone"])).isoformat(),
        "configEpoch": saved["config_epoch"],
        "scheduleConfigSha256": digest,
        "observedAtMs": stamp,
    }
    if include_receipt:
        receipt = row(
            db,
            "SELECT job_id FROM swarm_schedule_occurrences WHERE swarm_id=? AND config_epoch=? "
            "AND outcome='queued' AND json_extract(detail_json,'$.delegationId')=? "
            "ORDER BY created_ms DESC,id DESC LIMIT 1",
            (team["id"], saved["config_epoch"], scope["delegationId"]),
        )
        if receipt:
            evidence["lastQueuedJobId"] = receipt["job_id"]
    return evidence


class HostGoalScheduleSource:
    def __init__(self, db, fallback=None):
        self.db, self.fallback = db, fallback

    async def read_native(self, scope, *, include_receipt=False):
        return await self.db.call(
            lambda db: schedule_evidence(db, scope, now_ms(), include_receipt=include_receipt)
        )

    async def read(self, scope):
        schedule = await self.read_native(scope)
        if schedule is not None:
            return schedule
        if self.fallback is not None:
            return await self.fallback.read(scope)
        raise DomainError("GOAL_SCHEDULE_UNAVAILABLE", 503)
