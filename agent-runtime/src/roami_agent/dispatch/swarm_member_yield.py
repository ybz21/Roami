"""Cancel the original task only after a member yield has been admitted."""

from roami_agent.dispatch.task_cancellation import request_task_cancellation
from roami_agent.storage.swarm_member_yield import advance as advance_yield


def advance(db, job_id):
    return advance_yield(db, job_id, cancel_task=request_task_cancellation)
