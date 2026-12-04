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
from roami_publication.publication_media_reads import inspected_artifact
from roami_publication.tool_results import receipts


class ProjectToolAdmission:
    starter_tools = (
        "swarm_project_context",
        "swarm_publication_release",
        "swarm_publication_prepare",
        "swarm_publication_media",
        "swarm_publication_review",
    )
    command_paths = PROJECT_COMMAND_PATHS

    @staticmethod
    def operations(batch):
        return COORDINATION_OPERATIONS if batch["delegation"].get("projectId") else set()

    operation = staticmethod(operation)

    @staticmethod
    def artifact(artifact_id, evidence):
        return bool(
            inspected_artifact(
                evidence.retained_artifact(artifact_id, "publication_media"),
                receipts(
                    lambda before: evidence.receipts(
                        "swarm_publication_media", before_sequence=before
                    )
                ),
            )
        )

    @staticmethod
    def admit(batch, name, args, binding, evidence):
        if batch is None:
            raise DomainError("SWARM_COORDINATION_SCOPE_CONFLICT", 403)
        delegation = batch["delegation"]
        if not delegation.get("projectId"):
            return args, binding
        if name in SWARM_READS | SWARM_WRITES and args.get("swarmId") != batch["swarm_id"]:
            raise DomainError("SWARM_COORDINATION_SCOPE_CONFLICT", 403)
        if name in {"swarm_publication_prepare", "swarm_publication_release"} and (
            args.get("delegationId") != delegation["id"]
            or args.get("projectId") != delegation["projectId"]
        ):
            raise DomainError("SWARM_COORDINATION_SCOPE_CONFLICT", 403)
        if name in {"swarm_publication_review", "swarm_publication_media"}:
            version = evidence.action_version(args.get("versionId"))
            if not version or version["delegation_id"] != delegation["id"]:
                raise DomainError("SWARM_COORDINATION_SCOPE_CONFLICT", 403)
        if name == "swarm_project_update" and args.get("operation") != "record":
            raise DomainError("SWARM_COORDINATION_OPERATION_UNAVAILABLE", 403)
        if name == "project_okr_context":
            binding = {**binding, "coordinationProjectId": delegation["projectId"]}
        return project_write(batch, name, args, binding, evidence)
