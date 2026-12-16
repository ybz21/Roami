"""Task preparation, inherited budgets, verification and recovery."""

from roami_agent.dispatch.task_completion import TaskCompletionMixin
from roami_agent.dispatch.task_execution import TaskExecutionMixin
from roami_agent.dispatch.task_recovery import TaskRecoveryMixin
from roami_agent.dispatch.task_settlement import TaskSettlementMixin, execution_failure
from roami_agent.dispatch.task_verification import TaskVerificationMixin

__all__ = ["TaskDispatcher", "execution_failure"]


class TaskDispatcher(
    TaskExecutionMixin,
    TaskSettlementMixin,
    TaskVerificationMixin,
    TaskCompletionMixin,
    TaskRecoveryMixin,
):
    def __init__(
        self,
        database,
        tasks,
        executor,
        verifier,
        native_executor,
        wakeup,
        active,
        *,
        verification_timeout=None,
    ):
        self.db, self.tasks, self.executor, self.verifier = database, tasks, executor, verifier
        self.native_executor, self.wakeup, self.active = native_executor, wakeup, active
        self.verification_timeout = verification_timeout
        self.stopping = False
        self.verifying = set()
