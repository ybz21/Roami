"""Additional scoped operations supplied by the project integration."""

from roami_agent.protocol.errors import DomainError
from roami_okr.command_paths import PROJECT_COMMAND_PATHS
from roami_okr.coordination_catalog import (
    COORDINATION_OPERATIONS,
    SWARM_READS,
    SWARM_WRITES,
    operation,
)
from roami_okr.coordination_writes import project_write


class ProjectToolAdmission:
    starter_tools = ("swarm_project_context", "swarm_action_approval")
    command_paths = PROJECT_COMMAND_PATHS

    @staticmethod
    def operations(batch):
        return COORDINATION_OPERATIONS if batch["delegation"].get("projectId") else set()

    operation = staticmethod(operation)

    @staticmethod
    def artifact(artifact_id, evidence):
        # Project integration keeps no out-of-task artifact admission.
        return False

    @staticmethod
    def admit(batch, name, args, binding, evidence):
        if batch is None:
            raise DomainError("SWARM_COORDINATION_SCOPE_CONFLICT", 403)
        delegation = batch["delegation"]
        if not delegation.get("projectId"):
            return args, binding
        if name in SWARM_READS | SWARM_WRITES and args.get("swarmId") != batch["swarm_id"]:
            raise DomainError("SWARM_COORDINATION_SCOPE_CONFLICT", 403)
        if name == "swarm_project_update" and args.get("operation") != "record":
            raise DomainError("SWARM_COORDINATION_OPERATION_UNAVAILABLE", 403)
        if name == "project_okr_context":
            binding = {**binding, "coordinationProjectId": delegation["projectId"]}
        return project_write(batch, name, args, binding, evidence)
