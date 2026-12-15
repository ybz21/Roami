"""Share snapshot computation and serialization across a team's live subscribers."""

import asyncio
import logging
from collections import deque
from contextlib import asynccontextmanager

from roami_agent.dispatch.supervision import failure_delay
from roami_agent.protocol.serialization import encoded

log = logging.getLogger(__name__)
PAGE_CHARS = 64 * 1024
COLLECTIONS = {"work", "members", "retiredMembers", "posts", "mainMessages"}


def frame(sequence, kind, payload, *, final=True):
    return (
        (f"id: {sequence}\n" if final else "")
        + "data: "
        + encoded({"id": sequence, "kind": kind, "payload": payload})
        + "\n\n"
    )


def frames(sequence, value, base=None):
    raw = encoded(value)
    if len(raw) <= PAGE_CHARS:
        if base is None:
            return (frame(sequence, "swarm.snapshot", value),)
        return (frame(sequence, "swarm.delta", {"base": base, "patch": value}),)
    return tuple(
        frame(
            sequence,
            "swarm.snapshot.page",
            {
                "base": base,
                "page": offset // PAGE_CHARS,
                "chunk": raw[offset : offset + PAGE_CHARS],
                "final": offset + PAGE_CHARS >= len(raw),
            },
            final=offset + PAGE_CHARS >= len(raw),
        )
        for offset in range(0, len(raw), PAGE_CHARS)
    )


def snapshot_delta(previous, value):
    fields, items = {}, {}
    for key, field in value.items():
        prior = previous.get(key)
        if field == prior:
            continue
        if (
            key in COLLECTIONS
            and prior is not None
            and len(field) == len(prior)
            and all(before["id"] == after["id"] for before, after in zip(prior, field, strict=True))
        ):
            items[key] = {
                str(index): after
                for index, (before, after) in enumerate(zip(prior, field, strict=True))
                if before != after
            }
        else:
            fields[key] = field
    removed = sorted(previous.keys() - value.keys())
    return {"fields": fields, "items": items, **({"removed": removed} if removed else {})}


class SwarmStream:
    def __init__(self, runtime, owner, sid, conversation_id):
        self.runtime, self.owner, self.sid = runtime, owner, sid
        self.conversation_id = conversation_id
        self.subscribers = set()
        self.value = None
        self.full = self.delta = self.legacy = None
        self.base = None
        self.messages = deque(maxlen=256)
        self.worker = asyncio.create_task(self.run(), name="swarm-stream-" + sid)

    async def run(self):
        delay = 0
        with self.runtime.db.conversation_events.subscribe(self.conversation_id) as changed:
            while True:
                changed.clear()
                try:
                    value = await self.runtime.swarms.snapshot(
                        self.owner, self.sid, include_roster=True
                    )
                    if self.value is None or value["sequence"] > self.value["sequence"]:
                        self.publish(value)
                except Exception:  # noqa: BLE001 — stream supervision boundary
                    delay = failure_delay(log, "Team snapshot stream", delay, 0.25)
                    await asyncio.sleep(delay)
                    continue
                delay = 0
                await changed.wait()
                await asyncio.sleep(0.25)

    def publish(self, value):
        self.base = self.value["sequence"] if self.value is not None else None
        self.delta = None
        if self.value is not None:
            patch = snapshot_delta(self.value, value)
            self.delta = frames(value["sequence"], patch, self.base)
        self.value = value
        self.full = self.legacy = None
        for subscriber in self.subscribers:
            subscriber.set()

    def push_message(self, sequence, post):
        payload = {"swarmId": self.sid, "sequence": sequence, "post": post}
        self.messages.append((sequence, frame(sequence, "swarm.message", payload)))
        for subscriber in self.subscribers:
            subscriber.set()

    def pending_messages(self, cursor):
        if not self.messages:
            return cursor, ()
        out = []
        latest = cursor
        for sequence, message_frame in self.messages:
            if sequence > cursor:
                out.append(message_frame)
                latest = max(latest, sequence)
        return latest, tuple(out)

    def update(self, cursor, *, incremental, has_base):
        if self.value is None or self.value["sequence"] <= cursor:
            return cursor, ()
        sequence = self.value["sequence"]
        if not incremental:
            if self.legacy is None:
                self.legacy = (frame(sequence, "swarm.snapshot", self.value),)
            return sequence, self.legacy
        if has_base and cursor == self.base and self.delta is not None:
            return sequence, self.delta
        if self.full is None:
            self.full = frames(sequence, self.value)
        return sequence, self.full


class SwarmStreams:
    def __init__(self, runtime):
        self.runtime = runtime
        self.active = {}

    def publish_message(self, owner, sid, sequence, post):
        stream = self.active.get((owner, sid))
        if stream is not None:
            stream.push_message(sequence, post)

    @asynccontextmanager
    async def subscribe(self, owner, sid, conversation_id):
        key = owner, sid
        stream = self.active.get(key)
        if stream is None:
            stream = self.active[key] = SwarmStream(self.runtime, owner, sid, conversation_id)
        wake = asyncio.Event()
        stream.subscribers.add(wake)
        try:
            yield stream, wake
        finally:
            stream.subscribers.remove(wake)
            if not stream.subscribers:
                del self.active[key]
                stream.worker.cancel()
                await asyncio.gather(stream.worker, return_exceptions=True)
