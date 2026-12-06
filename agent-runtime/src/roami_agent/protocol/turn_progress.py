"""In-process activity and cancellation evidence for a supervised turn."""

import asyncio
from contextvars import ContextVar
from dataclasses import dataclass, field
from time import monotonic

turn_progress = ContextVar("turn_progress", default=None)


@dataclass
class TurnProgress:
    last_activity: float = field(default_factory=monotonic)
    expired: bool = False
    native_key: str | None = None
    native_state: str | None = None
    native_error: str | None = None
    native_activity: dict = field(default_factory=dict)
    native_stop: str = "not_submitted"
    native_prompt_mismatch: bool = False

    def touch(self):
        self.last_activity = monotonic()

    def check_active(self):
        if self.expired:
            raise asyncio.CancelledError

    def start_native(self, key):
        self.check_active()
        if self.native_key != key:
            self.native_key = key
            self.native_state = self.native_error = None
            self.native_activity.clear()
            self.native_prompt_mismatch = False
        self.native_stop = "unconfirmed"

    def observe_native(self, receipt):
        self.native_state = receipt.get("state")
        self.native_error = receipt.get("observationErrorCode")
        self.native_prompt_mismatch |= self.native_error == "SESSION_PROMPT_MISMATCH"
        for section, keys in (
            ("progress", ("activityMs",)),
            ("nativeToolActivity", ("lastToolResultMs",)),
        ):
            detail = receipt.get(section) or {}
            for key in keys:
                timestamp = detail.get(key)
                if type(timestamp) is int and timestamp > self.native_activity.get(key, 0):
                    self.native_activity[key] = timestamp
                    self.touch()
