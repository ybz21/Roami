"""Verify existing node schedules before accepting a Main's explicit waiting decision."""

from roami_agent.protocol.errors import DomainError
from roami_agent.storage.swarm_goal_schedule import check_wait, proposal, save_wait, wait_context


def same_schedule(previous, actual):
    ignored = {"observedAtMs", "nextTickMs", "scheduleConfigSha256"}
    if previous.get("scheduleConfigSha256") and actual.get("scheduleConfigSha256"):
        if previous["scheduleConfigSha256"] != actual["scheduleConfigSha256"]:
            return False
        ignored.add("scheduleSha256")
    return {key: value for key, value in previous.items() if key not in ignored} == {
        key: value for key, value in actual.items() if key not in ignored
    }


class GoalSchedule:
    def __init__(self, database, source):
        self.db, self.source = database, source

    async def wait(self, args, binding):
        reason = args["reason"].strip()
        if not reason:
            raise DomainError("SWARM_COORDINATION_SCOPE_CONFLICT", 403)
        context = await self.db.call(lambda db: wait_context(db, binding, swarm_id=args["swarmId"]))
        previous = await self.db.call(lambda db: proposal(db, binding))
        schedule = await self.source.read(context["scope"])
        if previous:
            if previous["reason"] != reason or any(
                previous.get(k) != v for k, v in context.items()
            ):
                raise DomainError("SWARM_GOAL_CHECKPOINT_CHANGED", 409)
            if not same_schedule(previous["schedule"], schedule):
                raise DomainError("GOAL_SCHEDULE_CHANGED", 409)
            schedule = previous["schedule"]
        return await self.db.call(
            lambda db: save_wait(db, binding, context, reason, schedule), write=True
        )

    async def current(self, binding):
        previous = await self.db.call(lambda db: proposal(db, binding))
        if previous is None:
            return None
        context = await self.db.call(lambda db: wait_context(db, binding))
        if any(previous.get(k) != v for k, v in context.items()):
            raise DomainError("SWARM_GOAL_CHECKPOINT_CHANGED", 409)
        actual = await self.source.read(context["scope"])
        if not same_schedule(previous["schedule"], actual):
            raise DomainError("GOAL_SCHEDULE_CHANGED", 409)
        return previous

    @staticmethod
    def check(db, binding, previous):
        check_wait(db, binding, previous)
