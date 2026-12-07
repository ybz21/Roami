"""Map a project calendar slot to a durable scheduled trigger."""

import re
from datetime import datetime
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

from roami_agent.protocol.errors import DomainError
from roami_agent.spi import ScheduleTrigger

_DATETIME_TYPE = datetime


def date_slot(delegation_id, *, timezone, slot, clock=None):
    if not isinstance(slot, str) or not re.fullmatch(r"[a-z][a-z0-9-]{0,39}", slot):
        raise DomainError("INVALID_SWARM_DAILY_SLOT")
    try:
        zone = ZoneInfo(timezone)
    except (ZoneInfoNotFoundError, TypeError, ValueError):
        raise DomainError("INVALID_SWARM_DAILY_TIMEZONE") from None
    stamp = clock or datetime.now(zone)
    if not isinstance(stamp, _DATETIME_TYPE) or stamp.tzinfo is None or stamp.utcoffset() is None:
        raise DomainError("INVALID_SWARM_DAILY_CLOCK")
    return {
        "delegationId": delegation_id,
        "timezone": timezone,
        "date": stamp.astimezone(zone).date().isoformat(),
        "slot": slot,
    }


def trigger(marker):
    return ScheduleTrigger(
        delegation_id=marker["delegationId"],
        key=marker,
    )


def check_trigger(marker, *, clock=None):
    if not {"timezone", "date", "slot"} <= marker.keys():
        return None
    today = date_slot(
        marker["delegationId"], timezone=marker["timezone"], slot=marker["slot"], clock=clock
    )["date"]
    if marker["date"] != today:
        if marker.get("kind") == "native_schedule":
            return "expired_schedule_date"
        return "date_slot_expired" if marker["date"] < today else "date_slot_future"
    return None
