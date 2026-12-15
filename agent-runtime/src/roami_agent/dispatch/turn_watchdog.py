"""Bound a leased turn independently of the scheduler heartbeat."""

import asyncio
import logging
from time import monotonic

from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.turn_progress import TurnProgress, turn_progress
from roami_agent.replies.notifications import Notifications
from roami_agent.storage.database import event, row
from roami_agent.storage.external_action_reconciliation import PROMPT_MISMATCH, reconcile_turn
from roami_agent.storage.reply_previews import clear_reply_previews

NO_PROGRESS_SECONDS = 10 * 60
WALL_CLOCK_SECONDS = 6 * 60 * 60
CHECK_SECONDS = 5
STOP_GRACE_SECONDS = 60
log = logging.getLogger(__name__)


def latest_event(db, turn_id):
    return db.execute("SELECT MAX(id) FROM events WHERE turn_id=?", (turn_id,)).fetchone()[0]


def _expire(db, turn, job, progress, code, started, cursor):
    current = row(db, "SELECT state,lease_epoch FROM turns WHERE id=?", (turn["id"],))
    if not current or current["lease_epoch"] != turn["lease_epoch"]:
        return "settled"
    if code == "TURN_NO_PROGRESS" and (
        monotonic() - progress.last_activity < NO_PROGRESS_SECONDS
        or latest_event(db, turn["id"]) != cursor
    ):
        return None
    if not db.execute(
        "UPDATE jobs SET state='failed' WHERE id=? AND state='running' AND lease_owner=? "
        "AND lease_epoch=?",
        (job["id"], job["lease_owner"], job["lease_epoch"]),
    ).rowcount:
        return "settled"
    if current["state"] == "running":
        clear_reply_previews(db, turn["id"])
        db.execute(
            "UPDATE turns SET state='interrupted',finished_ms=? WHERE id=?", (now_ms(), turn["id"])
        )
        db.execute(
            "UPDATE messages SET status='interrupted' WHERE turn_id=? AND status='streaming'",
            (turn["id"],),
        )
    payload = {
        "turnId": turn["id"],
        "jobId": job["id"],
        "leaseEpoch": turn["lease_epoch"],
        "error": code,
        "elapsedMs": round((monotonic() - started) * 1000),
        "idleMs": round((monotonic() - progress.last_activity) * 1000),
        "lastEventId": cursor,
        "nativeLaunchKey": progress.native_key,
        "nativeState": progress.native_state,
        "nativeObservationError": progress.native_error,
        "nativeStop": progress.native_stop,
    }
    if current["state"] == "running":
        event(db, turn["conversation_id"], "turn.interrupted", payload, turn_id=turn["id"])
    event(
        db,
        turn["conversation_id"],
        "turn.watchdog",
        payload,
        turn_id=turn["id"],
        key=f"turn.watchdog:{turn['id']}:{turn['lease_epoch']}",
    )
    if row(
        db,
        "SELECT 1 FROM conversations WHERE id=? AND deleted_ms IS NULL",
        (turn["conversation_id"],),
    ):
        Notifications.publish_system_in_transaction(
            db,
            turn["owner_id"],
            turn["conversation_id"],
            notice_code="TURN_WATCHDOG_TIMEOUT",
            source="turn_watchdog",
            dedupe_key=f"{turn['id']}:{turn['lease_epoch']}",
            priority="attention",
        )
    return "expired"


def _record_stop(db, turn, progress, finished):
    if not row(
        db, "SELECT 1 FROM turns WHERE id=? AND lease_epoch=?", (turn["id"], turn["lease_epoch"])
    ):
        return
    db.execute(
        "UPDATE tool_calls SET state='unknown',updated_ms=? "
        "WHERE turn_id=? AND lease_epoch IN (0,?) AND state IN ('planned','running')",
        (now_ms(), turn["id"], turn["lease_epoch"]),
    )
    native_error = PROMPT_MISMATCH if progress.native_prompt_mismatch else progress.native_error
    stop = event(
        db,
        turn["conversation_id"],
        "turn.watchdog.stop",
        {
            "turnId": turn["id"],
            "leaseEpoch": turn["lease_epoch"],
            "nativeStop": progress.native_stop,
            "nativeLaunchKey": progress.native_key,
            "nativeObservationError": native_error,
            "hostAwaitFinished": finished,
        },
        turn_id=turn["id"],
    )
    reconcile_turn(
        db, turn["id"], turn["lease_epoch"], stop_event_id=stop, native_error=native_error
    )


def _consume(task):
    if not task.cancelled():
        task.exception()


async def run_turn(database, turn, job, run, *, completion):
    cursor = await database.call(lambda db: latest_event(db, turn["id"]))
    progress = TurnProgress()
    started = progress.last_activity
    token = turn_progress.set(progress)
    try:
        task = asyncio.create_task(run(turn, "main", completion=completion))
    finally:
        turn_progress.reset(token)

    try:
        while True:
            now = monotonic()
            delay = min(
                CHECK_SECONDS,
                max(0, started + WALL_CLOCK_SECONDS - now),
                max(0, progress.last_activity + NO_PROGRESS_SECONDS - now),
            )
            done, _ = await asyncio.wait((task,), timeout=delay)
            if done:
                return task.result()
            current = await database.call(lambda db: latest_event(db, turn["id"]))
            if current != cursor:
                cursor = current
                progress.touch()
            now = monotonic()
            if now - started >= WALL_CLOCK_SECONDS:
                code = "TURN_WALL_CLOCK_LIMIT"
            elif now - progress.last_activity >= NO_PROGRESS_SECONDS:
                code = "TURN_NO_PROGRESS"
            else:
                continue
            outcome = await database.call(
                lambda db, code=code, cursor=cursor: _expire(
                    db, turn, job, progress, code, started, cursor
                ),
                write=True,
            )
            if outcome is not None:
                break
            # A committed event or state transition won the race with expiry.
            progress.touch()
            if now - started >= WALL_CLOCK_SECONDS:
                await asyncio.sleep(CHECK_SECONDS)
        progress.expired = True
        task.cancel(code)
        done, _ = await asyncio.wait((task,), timeout=STOP_GRACE_SECONDS)
        if outcome == "expired":
            await database.call(lambda db: _record_stop(db, turn, progress, bool(done)), write=True)
            log.warning(
                "Turn watchdog interrupted %s (%s), native stop=%s",
                turn["id"],
                code,
                progress.native_stop,
            )
    except BaseException:
        if not task.done() and not progress.expired:
            task.cancel()
            await asyncio.wait((task,), timeout=STOP_GRACE_SECONDS)
        raise
    finally:
        task.add_done_callback(_consume)
