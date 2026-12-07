"""Atomic turn claims for serialized conversation branches."""

import json

from roami_agent.conversation.idle import assert_main_idle
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import now_ms
from roami_agent.storage.database import event, row
from roami_agent.storage.swarm_coordination import admitted_batch
from roami_agent.storage.swarm_private_rounds import private_completion
from roami_agent.storage.transcript_repository import pending_question


class TurnMailbox:
    def __init__(self, database, *, hold_turn=None):
        self.db = database
        self.hold_turn = hold_turn

    async def claim(self, job):
        def write(db):
            current_job = row(db, "SELECT * FROM jobs WHERE id=? AND state='queued'", (job["id"],))
            if not current_job:
                return None
            payload = json.loads(current_job["payload_json"])
            if payload.get("nativeRouteRetry") and current_job["available_ms"] > now_ms():
                return None
            turn = row(
                db,
                "SELECT t.*,c.owner_id FROM turns t JOIN conversations c ON c.id=t.conversation_id WHERE t.id=? AND t.state='queued'",
                (current_job["aggregate_id"],),
            )
            if not turn:
                db.execute("UPDATE jobs SET state='done' WHERE id=?", (job["id"],))
                return None
            from roami_agent.storage.swarm_work_pause import conversation_paused

            if conversation_paused(db, turn["conversation_id"]) or (
                self.hold_turn and self.hold_turn(db, turn["conversation_id"])
            ):
                db.execute(
                    "UPDATE jobs SET available_ms=? WHERE id=?", (now_ms() + 1000, job["id"])
                )
                return None
            if turn["trigger_kind"] == "continuation" or payload.get("coordinationBatchId"):
                batch = row(
                    db, "SELECT id FROM swarm_coordination_batches WHERE turn_id=?", (turn["id"],)
                )
                if batch or payload.get("coordinationBatchId"):
                    try:
                        admitted_batch(db, turn["owner_id"], turn["id"])
                        conversation = row(
                            db, "SELECT * FROM conversations WHERE id=?", (turn["conversation_id"],)
                        )
                        assert_main_idle(db, conversation, ignore_turn_id=turn["id"])
                    except DomainError as exc:
                        if exc.code in {
                            "MAIN_BUSY",
                            "MAIN_WAITING_USER",
                            "SWARM_COORDINATION_PAUSED",
                        }:
                            db.execute(
                                "UPDATE jobs SET available_ms=? WHERE id=?",
                                (now_ms() + 1000, job["id"]),
                            )
                        else:
                            db.execute(
                                "UPDATE turns SET state='interrupted',finished_ms=? WHERE id=?",
                                (now_ms(), turn["id"]),
                            )
                            db.execute("UPDATE jobs SET state='done' WHERE id=?", (job["id"],))
                            event(
                                db,
                                turn["conversation_id"],
                                "turn.interrupted",
                                {"turnId": turn["id"], "error": exc.code},
                                turn_id=turn["id"],
                            )
                        return None
            completion = payload.get("completion")
            if completion and (
                private_completion(db, completion)
                or not row(
                    db,
                    "SELECT id FROM tasks WHERE id=? AND owner_id=? AND revision=? AND state=? AND NOT EXISTS(SELECT 1 FROM jobs j WHERE j.kind='task.steer' AND j.aggregate_id=tasks.id AND j.state='queued')",
                    (
                        completion.get("taskId"),
                        turn["owner_id"],
                        completion.get("taskRevision", 1),
                        completion.get("state"),
                    ),
                )
            ):
                db.execute(
                    "UPDATE turns SET state='interrupted',finished_ms=? WHERE id=?",
                    (now_ms(), turn["id"]),
                )
                db.execute("UPDATE jobs SET state='done' WHERE id=?", (job["id"],))
                return None
            # An open question owns the conversation: no other turn may answer over it.
            if pending_question(db, turn["branch_id"]):
                db.execute(
                    "UPDATE jobs SET available_ms=? WHERE id=?", (now_ms() + 1000, job["id"])
                )
                return None
            if row(
                db,
                "SELECT id FROM turns WHERE branch_id=? AND state='running'",
                (turn["branch_id"],),
            ):
                return None
            db.execute(
                "UPDATE turns SET state='running',lease_epoch=lease_epoch+1 WHERE id=?",
                (turn["id"],),
            )
            db.execute(
                "UPDATE jobs SET state='running',attempts=attempts+1 WHERE id=?", (job["id"],)
            )
            return dict(
                turn,
                state="running",
                lease_epoch=turn["lease_epoch"] + 1,
                resumed=bool(payload.get("deferred")),
                native_route_retry=payload.get("nativeRouteRetry", 0),
                **(
                    {"context_through_turn": payload["contextThroughTurn"]}
                    if payload.get("contextThroughTurn")
                    else {}
                ),
            )

        return await self.db.call(write, write=True)
