"""Main-owned collaboration plans over revision-bound managed tasks."""

import asyncio
from weakref import WeakValueDictionary

from roami_agent.dispatch.swarm_plan_builder import SwarmPlanBuilderMixin
from roami_agent.dispatch.swarm_plan_delivery import (
    CHAT_MEMBER_ACCEPTANCE,
    DEAD_SESSION_FAILURE_CODES,
    SwarmPlanDeliveryMixin,
)
from roami_agent.dispatch.swarm_plan_execution import SwarmPlanExecutionMixin
from roami_agent.dispatch.swarm_plan_posts import SwarmPlanPostsMixin
from roami_agent.dispatch.swarm_plan_registry import SwarmPlanRegistryMixin
from roami_agent.storage.swarm_repository import changed

__all__ = ["CHAT_MEMBER_ACCEPTANCE", "DEAD_SESSION_FAILURE_CODES", "SwarmPlans", "changed"]


class SwarmPlans(
    SwarmPlanRegistryMixin,
    SwarmPlanBuilderMixin,
    SwarmPlanExecutionMixin,
    SwarmPlanPostsMixin,
    SwarmPlanDeliveryMixin,
):
    def __init__(
        self,
        database,
        tasks,
        conversations,
        wakeup,
        *,
        settings=None,
        open_leader=None,
        scope_provider=None,
        memory_backend=None,
        check_reserved_provider=None,
        coordinator_sessions=None,
        scope_roster=None,
        artifacts=None,
    ):
        self.db, self.tasks, self.conversations, self.wakeup = (
            database,
            tasks,
            conversations,
            wakeup,
        )
        self.settings = settings
        self.scope_provider = scope_provider
        self.open_leader = scope_provider.open if scope_provider else open_leader
        self.memory_backend = memory_backend
        self.check_reserved_provider = check_reserved_provider
        self.coordinator_sessions = coordinator_sessions
        self.scope_roster = scope_roster
        self.artifacts = artifacts
        self.chat = None
        self.locks = WeakValueDictionary()
        self._message_listeners = []

    def add_message_listener(self, listener):
        if listener not in self._message_listeners:
            self._message_listeners.append(listener)

    def _emit_message(self, owner, sid, payload):
        if not payload or not self._message_listeners:
            return
        sequence, post = payload
        if post is None:
            return
        for listener in list(self._message_listeners):
            listener(owner, sid, sequence, post)

    def lock(self, swarm_id):
        return self.locks.setdefault(swarm_id, asyncio.Lock())
