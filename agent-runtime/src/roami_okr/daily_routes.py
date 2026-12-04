"""Project date-slot admission over the existing Swarm job queue."""

from pydantic import Field, ValidationError

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.http import Owner, Payload
from roami_agent.spi import current_delegation, queue_schedule_trigger
from roami_okr.date_trigger import date_slot, trigger
from roami_okr.readiness import queue_verification


class DailyGoalWake(Payload):
    delegationId: str = Field(min_length=1, max_length=200)
    projectId: str = Field(min_length=1, max_length=200)
    conversationId: str = Field(min_length=1, max_length=200)
    timezone: str = Field(min_length=1, max_length=100)
    date: str = Field(pattern=r"^\d{4}-\d{2}-\d{2}$")
    slot: str = Field(pattern=r"^[a-z][a-z0-9-]{0,39}$")
    dryRun: bool = False


def schedule_context(goal, context):
    try:
        body = DailyGoalWake.model_validate({**context, "delegationId": goal["id"]})
    except ValidationError:
        raise DomainError("INVALID_SWARM_WAKE_CONTEXT") from None
    if goal["projectId"] != body.projectId or goal["mainConversationId"] != body.conversationId:
        raise DomainError("PROJECT_MAIN_IDENTITY_MISMATCH", 409)
    marker = date_slot(goal["id"], timezone=body.timezone, slot=body.slot)
    if marker["date"] != body.date:
        raise DomainError("SWARM_DAILY_DATE_EXPIRED", 409)
    return trigger(marker), {"dailySlot": marker}


def mount_daily_routes(app, runtime):
    @app.post("/v1/swarms/{sid}/goal/daily")
    async def daily_goal(sid: str, body: DailyGoalWake, owner: Owner):
        def submit(db):
            goal = current_delegation(db, owner, sid, body.delegationId, allow_paused=True)
            occurrence, fields = schedule_context(goal, body.model_dump())
            if body.dryRun:
                return {"state": "prepared", "delivered": False, "swarmId": sid, **fields}
            queued = queue_schedule_trigger(db, owner, sid, goal["id"], occurrence)
            queue_verification(db, queued["jobId"])
            return {"state": "accepted", "delivered": True, **queued, **fields}

        result = await runtime.db.call(submit, write=not body.dryRun)
        if not body.dryRun:
            runtime.wakeup.set()
        return {"data": result}
