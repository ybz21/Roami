"""Registered capability for independently reviewed action handoffs."""

from roami_agent.coordinator.action_approval import coordinated_action_approval
from roami_agent.protocol.tools import Tool, object_schema


def register_coordinated_action_approval(registry, native_input):
    async def call(args, binding):
        return await coordinated_action_approval(
            registry.artifacts, binding, args, native_input, registry.approval_adapters
        )

    string = {"type": "string", "minLength": 1}
    registry.add(
        Tool(
            "swarm_action_approval",
            "Bind a business key to its original member with intent. Use retain to snapshot selected paths from an original task manifest, then use version to freeze the current succeeded task/revision/run, accountIdentity and deliverables. The project workflow may declare manifest.reviewEvidence as a map from a selected source path or artifact ID to a list of frozen evidence paths or IDs. Read all selected text and images and every declared evidence artifact with read artifact://ID before approval. Images must appear in the reviewing message's model input. The host binds file hashes and read receipts. The project evaluates what the evidence shows. Use handoff with the frozen account and window, read to inspect the chain, and verify to recheck it. For a frozen manifest with a registered approvalExecution adapter, use request after review and execute only in its host-admitted approval continuation.",
            object_schema(
                {
                    "swarmId": string,
                    "operation": {
                        "type": "string",
                        "enum": [
                            "intent",
                            "retain",
                            "version",
                            "review",
                            "handoff",
                            "read",
                            "verify",
                            "request",
                            "execute",
                        ],
                    },
                    "actionKind": {"type": "string", "pattern": "^[a-z][a-z0-9._-]{0,63}$"},
                    "businessKey": {"type": "string", "minLength": 1, "maxLength": 100},
                    "memberId": string,
                    "intentId": string,
                    "manifestArtifactId": string,
                    "manifestSha256": {"type": "string", "pattern": "^[0-9a-f]{64}$"},
                    "paths": {
                        "type": "array",
                        "items": string,
                        "minItems": 1,
                        "maxItems": 30,
                        "uniqueItems": True,
                    },
                    "versionId": string,
                    "manifest": {"type": "object"},
                    "authorTaskId": string,
                    "authorRevision": {"type": "integer", "minimum": 1},
                    "authorRunId": string,
                    "accountIdentity": string,
                    "decision": {"type": "string", "enum": ["approved", "rejected"]},
                    "feedback": {"type": "string", "maxLength": 4000},
                    "window": string,
                },
                ["swarmId", "operation"],
            ),
            call,
            main=True,
            effect="write",
        )
    )
