"""Durable delegation, native child branches and revision-bound executor reports."""

from roami_agent.dispatch.task_cancellation import TERMINAL, TaskCancellationMixin
from roami_agent.dispatch.task_creation import TaskCreationMixin
from roami_agent.dispatch.task_queries import TaskQueryMixin
from roami_agent.dispatch.task_reporting import TaskReportingMixin
from roami_agent.dispatch.task_revisions import TaskRevisions

__all__ = ["TERMINAL", "Tasks"]


class Tasks(
    TaskCreationMixin,
    TaskQueryMixin,
    TaskReportingMixin,
    TaskCancellationMixin,
):
    def __init__(
        self,
        database,
        conversations,
        *,
        max_depth=0,
        max_children=0,
        wakeup=None,
    ):
        self.db, self.conversations = database, conversations
        self.max_depth, self.max_children = max_depth, max_children
        self.wakeup = wakeup
        self.revisions = TaskRevisions(database)
        self.deliverables = None
