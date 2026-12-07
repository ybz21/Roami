"""Public contracts for applications composed with the Agent runtime."""

from collections.abc import Callable
from dataclasses import dataclass, field
from typing import Protocol

from roami_agent.conversation.message_content import MessageContent as MessageContextCodec
from roami_agent.coordinator.coordination_policy import SwarmCoordinationPolicy
from roami_agent.coordinator.main import ProjectMainUnbound, open_main, project_team
from roami_agent.coordinator.scope_access import ScopeAccess
from roami_agent.coordinator.tool_evidence import ToolEvidence
from roami_agent.protocol.http import Owner
from roami_agent.server.model_verification import verified_routes
from roami_agent.storage.action_approval import ActionApprovalLedger
from roami_agent.storage.approval_gate import pending_cards as pending_action_approvals
from roami_agent.storage.artifact_text_coverage import text_coverage
from roami_agent.storage.context_admission import assert_context_admitted
from roami_agent.storage.swarm_coordination_tasks import assert_dispatch_authorized
from roami_agent.storage.swarm_delegations import (
    current_delegation,
    source_digest,
    user_source,
    visible_source,
)
from roami_agent.storage.swarm_schedule_trigger import queue as queue_schedule_trigger
from roami_agent.storage.swarm_scopes import project_scope
from roami_agent.storage.task_deliverables import (
    OUTPUT_SUFFIXES,
    output_mime_type,
    output_path,
    read_output,
    reported_paths,
)
from roami_agent.tools.action_approval import register_coordinated_action_approval

__all__ = [
    "OUTPUT_SUFFIXES",
    "ActionApprovalLedger",
    "MemoryBackend",
    "MessageContextCodec",
    "Owner",
    "ProjectMainUnbound",
    "RuntimePlugin",
    "ScheduleTrigger",
    "ScopeAccess",
    "ScopeProvider",
    "ToolAdmissionHook",
    "assert_context_admitted",
    "assert_dispatch_authorized",
    "coordination_batch",
    "current_delegation",
    "open_main",
    "output_mime_type",
    "output_path",
    "pending_action_approvals",
    "project_scope",
    "project_team",
    "queue_schedule_trigger",
    "read_output",
    "register_coordinated_action_approval",
    "reported_paths",
    "source_digest",
    "text_coverage",
    "user_source",
    "verified_routes",
    "visible_source",
]

coordination_batch = SwarmCoordinationPolicy.context


class ScopeProvider(Protocol):
    def resolve(
        self, db, owner: str, conversation: str, target: dict
    ) -> tuple[str, str] | None: ...

    async def open(self, owner: str, title: str, target: dict) -> dict: ...

    async def roster(self, scope: tuple[str, str]) -> dict | None: ...

    async def workspace(self, scope: tuple[str, str]) -> dict: ...

    async def bound_scope(self, binding: dict) -> tuple[str, str] | None: ...


class ToolAdmissionHook(Protocol):
    starter_tools: tuple[str, ...]
    command_paths: dict

    def operations(self, batch: dict) -> set[str]: ...

    def admit(
        self, batch: dict, name: str, args: dict, binding: dict, evidence: ToolEvidence
    ) -> tuple[dict, dict]: ...

    def operation(self, tool): ...

    def artifact(self, artifact_id: str, evidence: ToolEvidence) -> bool: ...


class MemoryBackend(Protocol):
    """Threshold in UTF-8 bytes. Archive with the same CAS and operation key as the write."""

    rollover_threshold_bytes: int

    async def read(self, swarms, owner: str, team: str) -> dict | None: ...

    async def write(self, swarms, owner: str, team: str, spec: dict) -> dict | None: ...

    async def archive(self, swarms, owner: str, team: str, spec: dict) -> dict | None: ...

    def references(self, memory: dict) -> dict: ...


@dataclass(frozen=True)
class ScheduleTrigger:
    delegation_id: str
    key: dict

    def marker(self) -> dict:
        return {**self.key, "delegationId": self.delegation_id}


@dataclass(frozen=True)
class RuntimePlugin:
    message_context: MessageContextCodec | None = None
    scope_provider: Callable | None = None
    tools: ToolAdmissionHook | None = None
    builtin_skills: tuple = ()
    register_swarm_tools: Callable | None = None
    register_tools: Callable | None = None
    memory_backend: MemoryBackend | None = None
    schedule_source: Callable | None = None
    check_schedule_trigger: Callable | None = None
    schedule_context: Callable | None = None
    on_schedule: Callable | None = None
    coordination_guidance: Callable | None = None
    turn_images: Callable | None = None
    error_recovery: Callable | None = None
    control_jobs: Callable | None = None
    mount_intake: Callable | None = None
    status_capabilities: dict = field(default_factory=dict)
