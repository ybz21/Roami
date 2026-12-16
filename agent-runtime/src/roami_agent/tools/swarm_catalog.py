"""Discoverable Main coordination and task-bound member discussion."""

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.executor_kind import EXECUTOR_PATTERN
from roami_agent.protocol.swarm_memory import MEMORY_LIMIT_BYTES
from roami_agent.protocol.tools import Tool, object_schema


def register_swarm_tools(
    registry, swarms, *, confirm=None, artifacts=None, register_extensions=None
):
    async def main(binding, sid, *, include_memory=False):
        info = await swarms.identity(binding["owner"], sid)
        if binding.get("taskId") or info["mainConversationId"] != binding["conversation"]:
            raise DomainError("SWARM_MAIN_REQUIRED", 403)
        if include_memory:
            info["teamMemory"] = await swarms.memory_read(binding["owner"], sid)
        return info

    async def create(args, binding):
        return await swarms.create(
            binding["owner"],
            {
                **args,
                "mainConversationId": binding["conversation"],
                "commandKey": binding["turnId"] + ":" + binding["toolCallId"],
            },
            binding=binding,
        )

    async def plan(args, binding):
        await main(binding, args["swarmId"])
        return await swarms.plan(
            binding["owner"],
            args["swarmId"],
            {**args, "commandKey": binding["turnId"] + ":" + binding["toolCallId"]},
        )

    async def register_members(args, binding):
        await main(binding, args["swarmId"])
        return await swarms.register_members(
            binding["owner"],
            args["swarmId"],
            {**args, "commandKey": binding["turnId"] + ":" + binding["toolCallId"]},
        )

    async def change_members(args, binding):
        await main(binding, args["swarmId"])
        return await swarms.change_members(
            binding["owner"],
            args["swarmId"],
            {**args, "commandKey": binding["turnId"] + ":" + binding["toolCallId"]},
        )

    async def member(args, binding):
        await status(args, binding)
        value = await swarms.member(
            binding["owner"],
            args["swarmId"],
            args["memberId"],
            before=args.get("before"),
            limit=args.get("limit", 20),
        )
        if binding.get("taskId") and value["member"]["taskId"] != binding["taskId"]:
            raise DomainError("SWARM_MEMBER_REQUIRED", 403)
        return value

    async def status(args, binding):
        info = await swarms.snapshot(binding["owner"], args["swarmId"], include_roster=True)
        if binding.get("taskId"):
            if not any(item["task_id"] == binding["taskId"] for item in info["work"]):
                raise DomainError("SWARM_MEMBER_REQUIRED", 403)
        elif info["mainConversationId"] != binding["conversation"]:
            raise DomainError("SWARM_MAIN_REQUIRED", 403)
        return info

    async def post(args, binding):
        return await swarms.post(
            binding["owner"],
            args["swarmId"],
            {**args, "commandKey": binding["turnId"] + ":" + binding["toolCallId"]},
            binding=binding,
        )

    async def inbox(args, binding):
        result = await swarms.inbox(binding["owner"], args["swarmId"], args, binding=binding)
        if (post_ids := binding.get("coordinationInboxPostIds")) is not None:
            for item in result["items"]:
                item["inCurrentBatch"] = item["postId"] in post_ids
                if item["postId"] in binding.get("coordinationRecoverableReplyIds", ()):
                    item["canRecoverReply"] = True
        return result

    async def chat_read(args, binding):
        return await swarms.posts(
            binding["owner"],
            args["swarmId"],
            after=args.get("after"),
            before=args.get("before"),
            limit=args.get("limit", 20),
            binding=binding,
        )

    async def control(args, binding):
        await main(binding, args["swarmId"])
        return await swarms.control(
            binding["owner"],
            args["swarmId"],
            {**args, "commandKey": binding["turnId"] + ":" + binding["toolCallId"]},
        )

    async def dependencies(args, binding):
        await main(binding, args["swarmId"])
        return await swarms.dependencies(
            binding["owner"],
            args["swarmId"],
            {**args, "commandKey": binding["turnId"] + ":" + binding["toolCallId"]},
        )

    async def memory_read(args, binding):
        await status(args, binding)
        return await swarms.memory_read(
            binding["owner"],
            args["swarmId"],
            offset=args.get("offset"),
            limit=args.get("limit", 8000),
            expected_sha256=args.get("expectedSha256"),
        )

    async def memory_write(args, binding):
        info = await main(
            binding, args["swarmId"], include_memory=bool(binding.get("coordinationMemoryKey"))
        )
        turn_id = binding.get("turnId")
        if not isinstance(turn_id, str) or not turn_id or len(turn_id) > 100:
            raise DomainError("SWARM_MAIN_TURN_REQUIRED", 403)
        if (
            binding.get("coordinationMemoryKey")
            and (info.get("teamMemory") or {}).get("operationReceiptsSupported") is not True
        ):
            raise DomainError("SWARM_PROJECT_WRITE_RECEIPTS_UNAVAILABLE", 503)
        spec = {
            "content": args["content"],
            "expectedSha256": args["expectedSha256"],
            "toolTurnId": turn_id,
        }
        if binding.get("coordinationMemoryKey"):
            spec.update(mode="append", operationKey=binding["coordinationMemoryKey"])
        result = await swarms.memory_write(binding["owner"], args["swarmId"], spec)
        if binding.get("coordinationMemoryKey"):
            return {
                key: result[key] for key in ("available", "sha256", "source", "operationReceipt")
            }
        return result

    if register_extensions is not None:
        register_extensions(registry, swarms, main=main, status=status)

    async def verify(args, binding):
        if confirm is None or artifacts is None:
            raise DomainError("SWARM_VERIFICATION_UNAVAILABLE", 503)
        from roami_agent.storage.swarm_verification import verify as verify_artifacts

        return await verify_artifacts(swarms, confirm, artifacts, args, binding)

    string = {"type": "string", "minLength": 1}
    dep = object_schema(
        {"member": string, "revision": {"type": "integer", "minimum": 1}, "artifactId": string},
        ["member"],
    )
    item = object_schema(
        {
            "member": string,
            "memberId": string,
            "executor": {"type": "string", "pattern": EXECUTOR_PATTERN},
            "title": string,
            "goal": string,
            "acceptance": string,
            "integration": {"type": "boolean"},
            "deliverables": {
                "type": "array",
                "maxItems": 30,
                "items": object_schema(
                    {
                        "kind": {"type": "string", "enum": ["artifact", "external_action"]},
                        "description": string,
                        "mimeType": string,
                    },
                    ["kind", "description"],
                ),
            },
            "dependencies": {"type": "array", "items": dep},
        },
        ["member", "executor", "title", "goal", "acceptance"],
    )
    for name, description, schema, call, is_main, effect in [
        (
            "swarm_members_register",
            "Register persistent roles without dispatching tasks or pretending an instance is running. This opts the team into stable-member planning: subsequent swarm_plan items must specify memberId from this receipt. Reuse existing stable member IDs for later work. Existing roles keep their executor and duty; command retries are idempotent.",
            object_schema(
                {
                    "swarmId": string,
                    "expectedRevision": {"type": "integer", "minimum": 1},
                    "members": {
                        "type": "array",
                        "minItems": 1,
                        "maxItems": 100,
                        "items": object_schema(
                            {
                                "name": string,
                                "executor": {
                                    "type": "string",
                                    "pattern": EXECUTOR_PATTERN,
                                },
                                "duty": string,
                            },
                            ["name", "executor", "duty"],
                        ),
                    },
                },
                ["swarmId", "expectedRevision", "members"],
            ),
            register_members,
            True,
            "write",
        ),
        (
            "swarm_members_lifecycle",
            "Apply a requested roster reduction or restoration in this Main's existing team. Read swarm_status first for the current revision and exact stable member IDs. Retire only after assigned work is settled and no active scheduled delegation still selects the role. Keep the original role history, memory and provider identity. Restore the same ID for a returning role. Restoration does not dispatch work.",
            object_schema(
                {
                    "swarmId": string,
                    "expectedRevision": {"type": "integer", "minimum": 1},
                    "action": {"type": "string", "enum": ["retire", "restore"]},
                    "memberIds": {
                        "type": "array",
                        "minItems": 1,
                        "maxItems": 100,
                        "items": {"type": "string", "minLength": 1, "maxLength": 200},
                    },
                },
                ["swarmId", "expectedRevision", "action", "memberIds"],
            ),
            change_members,
            True,
            "write",
        ),
        (
            "swarm_member",
            "Read a persistent member and its paginated execution rounds. Round requests, attempts and acceptance stay distinct; delivery is not completion. Main reads its team, workers only their own member history. Use task_steer with the existing task ID for subsequent rounds.",
            object_schema(
                {
                    "swarmId": string,
                    "memberId": string,
                    "before": {"type": "integer", "minimum": 1},
                    "limit": {"type": "integer", "minimum": 1, "maximum": 50},
                },
                ["swarmId", "memberId"],
            ),
            member,
            True,
            "read",
        ),
        (
            "swarm_verify",
            "Main independently verifies a waiting task in its own Swarm at the exact revision/runId. Call task_status with its exact taskId and use reviewEvidence to select current-run text artifacts. Fully read each with read artifact://ID (artifact_read, not filesystem file_read) in this turn, before this assistant message. Metadata, partial pages, execution summaries and checks text alone are not proof. If the task declares no artifacts, use an empty artifactIds list and describe the independent checks performed. Complete text pages may be read across calls; binary and external-action acceptance stays with UI/host. All external_action tasks are rejected here, even with user-consent claims. accepted=false records rejection with checks. This never executes or retries the task.",
            object_schema(
                {
                    "swarmId": string,
                    "taskId": string,
                    "revision": {"type": "integer", "minimum": 1},
                    "runId": string,
                    "accepted": {"type": "boolean"},
                    "checks": {"type": "string", "minLength": 1, "maxLength": 8000},
                    "artifactIds": {
                        "type": "array",
                        "maxItems": 30,
                        "uniqueItems": True,
                        "items": string,
                    },
                },
                ["swarmId", "taskId", "revision", "runId", "accepted", "checks", "artifactIds"],
            ),
            verify,
            True,
            "write",
        ),
        (
            "swarm_memory_read",
            (
                "Read durable shared team knowledge. Use offset (characters) and limit to reload "
                "a page, or follow nextRead from a memory preview. expectedSha256 keeps pages on "
                "the same revision. Workers may read only their bound team."
            ),
            object_schema(
                {
                    "swarmId": string,
                    "offset": {"type": "integer", "minimum": 0},
                    "limit": {"type": "integer", "minimum": 1, "maximum": 8000},
                    "expectedSha256": {"type": "string", "pattern": "^[a-f0-9]{64}$"},
                },
                ["swarmId"],
            ),
            memory_read,
            True,
            "read",
        ),
        (
            "swarm_memory_write",
            "Main updates shared team knowledge using the last read expectedSha256. Preserve source provenance, decisions and unresolved claims; do not call claims verified without evidence. Write real knowledge only; never probe a live write with placeholder or test content. Read help/schema instead. Never store secrets.",
            object_schema(
                {
                    "swarmId": string,
                    "content": {"type": "string", "maxLength": MEMORY_LIMIT_BYTES},
                    "expectedSha256": string,
                },
                ["swarmId", "content", "expectedSha256"],
            ),
            memory_write,
            True,
            "write",
        ),
        (
            "swarm_dependencies",
            "Update a work item's required upstream revisions after confirmed stopping, or retry a known failed dispatch. Never replace a task or executor; resume existing work through task_steer after rebinding verified dependencies. Rejects cycles and unknown/still-running attempts.",
            object_schema(
                {
                    "swarmId": string,
                    "expectedRevision": {"type": "integer", "minimum": 1},
                    "workId": string,
                    "dependencies": {"type": "array", "items": dep},
                },
                ["swarmId", "expectedRevision", "workId", "dependencies"],
            ),
            dependencies,
            True,
            "write",
        ),
        (
            "swarm_create",
            "Create a collaborative swarm bound to this existing Main conversation. No separate commander. Discover swarm_plan to assign managed tasks.",
            object_schema(
                {"name": string, "goal": string, "target": {"type": "object"}}, ["name", "goal"]
            ),
            create,
            True,
            "write",
        ),
        (
            "swarm_plan",
            "Assign work at expectedRevision. When memberProtocol=1, every item must use the exact memberId of a registered role; unregistered replacement names are rejected. Register genuine new roles separately with swarm_members_register. Legacy teams retain named-plan compatibility. Select appropriate executors (native means Roami Worker), explicit goals and acceptance. Declare deliverables for requested files (kind=artifact, mimeType such as video/mp4) and real external actions (kind=external_action). Text plans and URLs do not satisfy them; external actions need a concrete receipt and explicit user acceptance. Read-only research may omit deliverables; integration=true is a final integration task that depends on all other items. Hard dependencies dispatch only after verified matching revisions. Members are long-lived roles, not execution rounds. Reuse the original member/task with task_steer for later work and keep its conversation, executor and workspace; never append r2/r3 replacements. Unknown launches never retry as new tasks.",
            object_schema(
                {
                    "swarmId": string,
                    "expectedRevision": {"type": "integer", "minimum": 1},
                    "items": {"type": "array", "minItems": 1, "maxItems": 100, "items": item},
                },
                ["swarmId", "expectedRevision", "items"],
            ),
            plan,
            True,
            "write",
        ),
        (
            "swarm_status",
            "Read your swarm group chat, work items, dependencies and authoritative task state; reports are not verification. Large histories include a bounded overview of current member/task/revision/run identities; use task_status for results, swarm_inbox_read for pending messages and swarm_member for history rather than paging the whole snapshot. Main may inspect only its bound conversation; workers only their own group.",
            object_schema({"swarmId": string}, ["swarmId"]),
            status,
            True,
            "read",
        ),
        (
            "swarm_post",
            "Post to group chat (use @teammate/@main/@all in text to wake teammates) or send a private direct message (set audience='member' with recipient name/ID or recipientMemberId). Default progress is discussion. question/blocker/handoff persist in the original Main inbox. Preserve messageKey for retries. reply needs replyTo and records an actual response.",
            object_schema(
                {
                    "swarmId": string,
                    "text": string,
                    "kind": {
                        "type": "string",
                        "enum": ["progress", "question", "blocker", "handoff", "reply"],
                    },
                    "messageKey": {"type": "string", "minLength": 1, "maxLength": 200},
                    "replyTo": {"type": "integer", "minimum": 1},
                    "recipientMemberId": string,
                    "recipient": string,
                    "audience": {"type": "string", "enum": ["member"]},
                },
                ["swarmId", "text"],
            ),
            post,
            True,
            "write",
        ),
        (
            "swarm_chat_read",
            "Read the group chat for your bound team. Use after=latestId for newer posts or before=oldestId for earlier posts. Use a post id as replyTo when posting a reply.",
            object_schema(
                {
                    "swarmId": string,
                    "after": {"type": "integer", "minimum": 1},
                    "before": {"type": "integer", "minimum": 1},
                    "limit": {"type": "integer", "minimum": 1, "maximum": 100},
                },
                ["swarmId"],
            ),
            chat_read,
            True,
            "read",
        ),
        (
            "swarm_inbox_read",
            "Read pending group messages addressed to your bound Main or persistent member. Records retrieval, not understanding, resolution or task success. Unanswered messages remain pending. Replies use swarm_post kind=reply and the original postId. sourceCurrent=false is historical evidence; do not apply it to a new task revision.",
            object_schema(
                {
                    "swarmId": string,
                    "before": {"type": "integer", "minimum": 1},
                    "limit": {"type": "integer", "minimum": 1, "maximum": 100},
                },
                ["swarmId"],
            ),
            inbox,
            True,
            "read",
        ),
        (
            "swarm_control",
            "Pause/resume new dispatches, stop managed tasks with existing cancellation, or archive without closing member sessions. No automatic resource cleanup.",
            object_schema(
                {
                    "swarmId": string,
                    "expectedRevision": {"type": "integer", "minimum": 1},
                    "action": {"type": "string", "enum": ["pause", "resume", "stop", "archive"]},
                },
                ["swarmId", "expectedRevision", "action"],
            ),
            control,
            True,
            "write",
        ),
    ]:
        registry.add(Tool(name, description, schema, call, main=is_main, effect=effect))
