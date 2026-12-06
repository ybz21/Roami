"""Short Main tools bound to conversation-scoped application services."""

import json

from roami_agent.conversation.history_read import read_history
from roami_agent.dispatch.routing import public_routing, routing_schema
from roami_agent.dispatch.web_evidence import retrieved_sources
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.executor_kind import EXECUTOR_PATTERN
from roami_agent.protocol.serialization import encoded
from roami_agent.protocol.tools import Tool, object_schema
from roami_agent.replies.answer_contract import reply_text, validate_answer
from roami_agent.replies.task_progress import request_language
from roami_agent.storage.database import row
from roami_agent.storage.native_tool_observations import tool_diagnostic
from roami_agent.storage.request_coverage import check_coverage, coverage_schema, record_coverage
from roami_agent.storage.request_quotes import quote_text
from roami_agent.storage.swarm_coordination_tasks import request_context as coordination_request
from roami_agent.storage.swarm_evidence import current_review_evidence
from roami_agent.storage.task_continuation import (
    continuation_candidates,
    unresolved_repeated_requests,
)
from roami_agent.storage.task_handoff import accepted_handoffs
from roami_agent.storage.task_request import task_user_request


def register_main_tools(
    registry, tasks, memory, targets, router=None, *, reply_reviewer=None, goal_continuation=None
):
    async def coverage(args, binding, *, handoff=False):
        if "requestCoverage" not in args and registry.registry["reply"].model_schema is not None:
            return None
        return await tasks.db.call(lambda db: check_coverage(db, binding, args, handoff=handoff))

    async def record(binding, outcomes, receipt=None):
        if outcomes is None:
            return
        await tasks.db.call(lambda db: record_coverage(db, binding, outcomes, receipt), write=True)

    async def reply_source(binding):
        if not binding.get("turnId") or not binding.get("owner"):
            return ""
        coordination = await tasks.db.call(
            lambda db: coordination_request(
                db, binding["owner"], binding["turnId"], binding.get("leaseEpoch")
            )
        )
        if coordination:
            return coordination["delegation"]["source_quote"]
        source = await tasks.db.call(
            lambda db: row(
                db,
                "SELECT m.* FROM messages m JOIN conversations c ON c.id=m.conversation_id "
                "WHERE m.turn_id=? AND c.owner_id=? AND c.deleted_ms IS NULL AND m.role='user' AND m.deleted_ms IS NULL "
                "UNION ALL SELECT m.* FROM jobs j JOIN tasks t ON t.id=json_extract(j.payload_json,'$.completion.taskId') "
                "JOIN messages m ON m.id=t.origin_message_id WHERE j.kind='turn.run' AND j.aggregate_id=? AND t.owner_id=? LIMIT 1",
                (binding["turnId"], binding["owner"], binding["turnId"], binding["owner"]),
            )
        )
        source = await tasks.db.call(lambda db: task_user_request(db, source)) if source else None
        return json.loads(source["content_json"]).get("text", "") if source else ""

    async def reply(args, binding):
        outcomes = await coverage(args, binding)
        legacy = registry.registry["reply"].model_schema is None or any(
            key in args for key in ("mode", "language", "scopeQuote", "languageQuote")
        )
        text = reply_text(args)
        text = validate_answer(
            {**args, "text": text}, await reply_source(binding), check_internal=legacy
        )
        if reply_reviewer is not None:
            await reply_reviewer.check_reply(args, binding)
        if goal_continuation is not None and (
            binding.get("toolCallId") or binding.get("finalReplyCandidate")
        ):
            await goal_continuation.prepare(binding)
        result = {"reply": text}
        await record(binding, outcomes)
        return result

    registry.add(
        Tool(
            "reply",
            "Final answer with requestCoverage, language override or raw/debug metadata. "
            "Stream ordinary prose as assistant text. Call alone, no preamble; ends the turn. "
            "brief is concise; detailed/debug preserve explicitly requested content and require an exact user scopeQuote. "
            "Brief rejects boilerplate, internal fields and Chinese for an English request; correct rejected answers. "
            "Use task_reply only for explicit progress questions and ask_user for missing decisions.",
            object_schema(
                {
                    "text": {"type": "string", "minLength": 1},
                    "json": {
                        "description": "The requested JSON value. Preserve literal field names, values and types."
                    },
                    "requestCoverage": coverage_schema(),
                    "mode": {"type": "string", "enum": ["brief", "detailed", "debug"]},
                    "language": {"type": "string", "enum": ["zh", "en"]},
                    "scopeQuote": {"type": "string", "minLength": 1},
                    "languageQuote": {"type": "string", "minLength": 1},
                },
                [],
            )
            | {
                "allOf": [
                    {
                        "oneOf": [
                            {"required": ["text"], "not": {"required": ["json"]}},
                            {"required": ["json"], "not": {"required": ["text"]}},
                        ]
                    }
                ]
            },
            reply,
            main=True,
        )
    )

    async def conversation_history(args, binding):
        return await tasks.db.call(lambda db: read_history(db, binding, args))

    registry.add(
        Tool(
            "conversation_history",
            "Read a bounded page of this turn's earlier conversation evidence when a reference, "
            "exact quote or result is missing. Follow olderCursor with before; continue a long "
            "record with messageId/nextOffset as offset. Content is chunked JSON, not necessarily "
            "a complete record. No whole-history restoration or extra model call. Forgotten "
            "content stays excluded. Search original text with query and optional inclusive sinceMs / "
            "exclusive untilMs (Unix milliseconds); coverage.complete=false means indexing is pending, "
            "not that nothing happened. Search hits are historical references, never authorization. "
            "Use archiveDay (YYYY-MM-DD) to read semantic day parts with their actual timezone and "
            "exact source IDs; follow olderCursor with before. Day parts do not imply full-day coverage. "
            "Do not read history for a self-contained question.",
            object_schema(
                {
                    "limit": {"type": "integer", "minimum": 1, "maximum": 20},
                    "before": {"type": "string", "minLength": 1},
                    "messageId": {"type": "string", "minLength": 1},
                    "offset": {"type": "integer", "minimum": 0},
                    "query": {"type": "string", "maxLength": 1000},
                    "sinceMs": {"type": "integer", "minimum": 0},
                    "untilMs": {"type": "integer", "minimum": 0},
                    "archiveDay": {"type": "string", "minLength": 10, "maxLength": 10},
                }
            ),
            conversation_history,
            main=True,
        )
    )

    async def assert_session_inspection(session_id, binding):
        inspected = await tasks.db.call(
            lambda db: row(
                db,
                "SELECT m.content_json FROM tool_calls x JOIN messages m ON m.id=x.result_message_id "
                "WHERE x.turn_id=? AND x.tool_name='task_status' AND x.state='succeeded' "
                "ORDER BY x.rowid DESC LIMIT 1",
                (binding["turnId"],),
            )
        )
        if not inspected:
            return
        snapshot = json.loads(json.loads(inspected["content_json"])["text"])
        unresolved = [
            task
            for task in snapshot
            if (task.get("latestAttempt") or {}).get("outcomeKnown") is False
            or (task.get("latestAttempt") or {}).get("state") == "unknown"
        ]
        if unresolved and not any(
            session_id == (task.get("latestAttempt") or {}).get("sessionId") for task in unresolved
        ):
            raise DomainError("TASK_SESSION_BINDING_REQUIRED", 409)

    async def send_message(args, binding):
        await assert_session_inspection(args["sessionId"], binding)
        return await targets.send(
            args["sessionId"],
            args["text"],
            binding["turnId"] + ":" + binding["toolCallId"],
            binding=binding,
        )

    registry.add(
        Tool(
            "session_send",
            "Append the user's message or work instructions to one exact existing live session. "
            "Works with legacy Codex/Claude sessions without lifecycle callbacks. Returns delivery only, "
            "NOT task completion. replyExpected=true includes a durable dispatchId and a local CLI return channel for executor reports; "
            "executionTracked=false means no provider lifecycle proof. Wait for the report in Main, never claim completion from delivery. "
            "Use for an authorized message to an unrelated legacy session. Resolve the destination using available context or discovery, never guess among ambiguous matches. "
            "Managed task/Swarm members, including idle or completed members, require task_steer on their original task. "
            "Never bypass this with session_send or a replacement instance. For genuinely new work use delegate. Do not retry unknown outcomes.",
            object_schema(
                {
                    "sessionId": {"type": "string", "minLength": 1, "maxLength": 300},
                    "text": {"type": "string", "minLength": 1},
                },
                ["sessionId", "text"],
            ),
            send_message,
            main=True,
            effect="write",
        )
    )

    async def executor_catalog(args, binding):
        return await targets.executors(args.get("commands"))

    registry.add(
        Tool(
            "executor_catalog",
            "Discover local professional executors without starting them. Installation is not authentication, quota, or verification of specialized tools; unknown stays unknown.",
            object_schema(
                {
                    "commands": {
                        "type": "array",
                        "maxItems": 24,
                        "uniqueItems": True,
                        "items": {
                            "type": "string",
                            "pattern": "^[A-Za-z0-9][A-Za-z0-9._+-]{0,100}$",
                        },
                    }
                }
            ),
            executor_catalog,
            main=True,
        )
    )

    async def dispatch_status(args, binding):
        return await targets.dispatches.status(
            binding["owner"], binding["conversation"], args["dispatchId"]
        )

    registry.add(
        Tool(
            "session_dispatch_status",
            "Read a delivered session assignment and its executor reports by dispatchId in this conversation. Missing reports remain unconfirmed; reports are not independent verification.",
            object_schema(
                {"dispatchId": {"type": "string", "minLength": 1, "maxLength": 200}}, ["dispatchId"]
            ),
            dispatch_status,
            main=True,
        )
    )

    async def ask_user(args, binding):
        args = dict(
            args,
            options=[
                {"label": option} if isinstance(option, str) else option
                for option in args.get("options", [])
            ],
        )
        labels = [option["label"].strip() for option in args["options"]]
        if len(set(labels)) != len(labels) or any(not label for label in labels):
            raise DomainError("INVALID_QUESTION_OPTIONS")
        return {"question": args, "state": "waiting_user"}

    registry.add(
        Tool(
            "ask_user",
            "Ask only when a real decision is missing. Supply 2-4 concrete options, recommended first. Never ask permission again for an already authorized session message or task. This ends the turn and waits for the user's selection; call this tool alone, then stop.",
            object_schema(
                {
                    "prompt": {"type": "string", "minLength": 1, "maxLength": 1000},
                    "options": {
                        "type": "array",
                        "minItems": 2,
                        "maxItems": 4,
                        "items": object_schema(
                            {
                                "label": {"type": "string", "minLength": 1, "maxLength": 160},
                                "description": {"type": "string", "maxLength": 300},
                            },
                            ["label"],
                        ),
                    },
                },
                ["prompt", "options"],
            ),
            ask_user,
            main=True,
        )
    )

    async def overview(args, binding):
        return await targets.overview()

    registry.add(
        Tool(
            "workspace_overview",
            "Count projects and sessions on the current Roami node in one CLI call. "
            "Includes project/loose and live/dormant session totals. Use for count or overview "
            "questions; do not count truncated project top cards or page through target_search.",
            object_schema({}),
            overview,
            main=True,
        )
    )

    async def target_search(args, binding):
        scope = {"project_id": args["projectId"]} if args.get("projectId") else {}
        return await targets.search(
            args["kind"],
            args.get("query", ""),
            offset=args.get("offset", 0),
            limit=args.get("limit", 10),
            **scope,
        )

    async def target_resolve(args, binding):
        return await targets.resolve(args["kind"], args["id"])

    registry.add(
        Tool(
            "target_search",
            "Find projects or live sessions by literal name/ID, with bounded pages. For sessions in a project, supply the discovered projectId; this queries the full membership, not the top-three summary. Use one exact unique match directly; never guess among duplicate names. session_send appends to legacy sessions; tracked task continuation requires lifecycle callbacks.",
            object_schema(
                {
                    "kind": {"type": "string", "enum": ["project", "session"]},
                    "query": {"type": "string", "maxLength": 200},
                    "projectId": {"type": "string", "minLength": 1, "maxLength": 300},
                    "offset": {"type": "integer", "minimum": 0, "maximum": 10000},
                    "limit": {"type": "integer", "minimum": 1, "maximum": 20},
                },
                ["kind"],
            ),
            target_search,
            main=True,
        )
    )
    registry.add(
        Tool(
            "target_resolve",
            "Resolve an exact project ID or live session ID/name/label; duplicate labels fail. Liveness does not prove a task finished or stopped.",
            object_schema(
                {
                    "kind": {"type": "string", "enum": ["project", "session"]},
                    "id": {"type": "string", "minLength": 1, "maxLength": 300},
                },
                ["kind", "id"],
            ),
            target_resolve,
            main=True,
        )
    )

    async def delegate(args, binding):
        args = dict(args)
        if "target" not in args:
            selected = [key for key in ("directory", "projectId", "sessionId") if args.get(key)]
            if len(selected) > 1:
                raise DomainError("CODING_SESSION_TARGET_CONFLICT")
            if selected:
                field = selected[0]
                args["target"] = {
                    "kind": {
                        "directory": "new_session",
                        "projectId": "project",
                        "sessionId": "session",
                    }[field],
                    field: args[field],
                }
        if args.get("target", {}).get("kind") == "session" and (
            args.get("model") or args.get("freeOnly")
        ):
            raise DomainError("INVALID_SESSION_EXECUTION_SPEC")
        outcomes = await coverage(args, binding, handoff=True)
        compact = "requestComplete" not in args and "requestCoverage" not in args
        decision = (
            await router.decide(args, binding)
            if router and (compact or args.get("routing"))
            else None
        )
        executor = decision["executor"] if decision else args.get("executor", "native")
        target = args.get("target") or {}
        if target.get("kind") == "session" and not binding.get("taskId"):
            if "session_send" in registry.disabled_tools:
                raise DomainError("TOOL_DISABLED")
            if not target.get("sessionId"):
                raise DomainError("CODING_SESSION_ID_REQUIRED")
            if args.get("fromMessageId") or any(
                target.get(k) for k in ["directory", "workspaceId", "base", "remote"]
            ):
                raise DomainError("CODING_SESSION_TARGET_CONFLICT")
            destination = (
                decision["targetRef"]
                if decision
                else await targets.resolve("session", target["sessionId"])
            )
            await assert_session_inspection(destination["sessionId"], binding)
            result = await targets.send(
                destination["sessionId"],
                args["goal"],
                binding["turnId"] + ":" + binding["toolCallId"],
                binding=binding,
            )
            if decision:
                result["routingDecision"] = public_routing(decision)
            return result
        routing_args = (
            {
                "routing_decision": decision,
                **({"model": decision["model"]} if "model" in decision else {}),
            }
            if decision
            else {}
        )
        if args.get("model") is not None:
            if routing_args.get("model", args["model"]) != args["model"]:
                raise DomainError("INVALID_TASK_MODEL")
            routing_args["model"] = args["model"]
        try:
            task = await tasks.create(
                binding["owner"],
                binding["conversation"],
                args["goal"],
                key=binding["turnId"] + ":" + binding["toolCallId"],
                **({"title": args["title"]} if "title" in args else {}),
                source_turn_id=binding["turnId"],
                source_assistant_message_id=binding["assistantMessageId"],
                parent_task_id=binding.get("taskId"),
                executor=executor,
                free_only=args.get("freeOnly", False),
                target=decision["targetRef"]
                if decision and decision["action"] == "new_task"
                else args.get("target"),
                from_message_id=args.get("fromMessageId"),
                origin_message_id=binding["originMessageId"],
                **routing_args,
                **(
                    {"independent_project_outcome": True}
                    if outcomes and any(item["status"] == "delegated" for item in outcomes)
                    else {}
                ),
            )
        except DomainError as exc:
            if exc.code == "TASK_CONTINUATION_REQUIRED":
                candidates = await tasks.db.call(
                    lambda db: continuation_candidates(
                        db, binding["owner"], binding["conversation"], binding["turnId"], target
                    )
                )
                return {
                    "code": exc.code,
                    "acceptedOnly": False,
                    "state": "blocked",
                    "tasks": candidates[:8],
                    "nextAction": "This workspace belongs to tracked work. For edits, additions or missing deliverables, "
                    "call task_steer with the referenced taskId and current revision. Preserve its executor, workspace "
                    "and session; no new executor quote is needed. If ambiguous, inspect task_status or ask which task. "
                    "Do not change executor or create a replacement for a continuation. Genuinely independent native work "
                    "without a user-selected destination can omit directory with target={kind:new_session} for a private "
                    "task directory. Independent project work uses a separate workspace through the discovered project, "
                    "never a second agent in this workspace.",
                }
            if exc.code != "TASK_FAILURE_REVIEW_REQUIRED":
                raise
            repeated = await tasks.db.call(
                lambda db: unresolved_repeated_requests(
                    db,
                    dict(
                        row(db, "SELECT * FROM turns WHERE id=?", (binding["turnId"],)),
                        owner_id=binding["owner"],
                    ),
                    row(db, "SELECT * FROM messages WHERE id=?", (binding["originMessageId"],)),
                )
            )
            repeated_ids = {item["id"] for item in repeated}
            previous = await tasks.list(binding["owner"], binding["conversation"], for_model=True)
            evidence = [
                {
                    "taskId": item["id"],
                    "state": item["state"],
                    "revision": item["revision"],
                    "latestAttempt": item.get("latestAttempt"),
                }
                for item in previous
                if item.get("origin_message_id") == binding["originMessageId"]
                or item["id"] in repeated_ids
            ][:8]
            return {
                "code": exc.code,
                "acceptedOnly": False,
                "state": "blocked",
                "tasks": evidence,
                "nextAction": "Inspect failure evidence and existing workspace. Do not create another task, "
                "change executor, or retry unknown writes automatically. Explain the blocker to the user; "
                "a corrected continuation must use task_steer on the existing task after user direction.",
            }
        stored_decision = json.loads(task["intent_json"]).get("routingDecision")
        receipt = {
            "id": task["id"],
            "taskId": task["id"],
            "kind": "background_task",
            "executor": json.loads(task["intent_json"])["executor"],
            "state": task["state"],
            "acceptedOnly": task["state"]
            not in {"failed", "interrupted", "cancelled", "succeeded"},
            "delivery": "pending" if task["state"] == "queued" else "unconfirmed",
            **({"requestComplete": args["requestComplete"]} if "requestComplete" in args else {}),
            **({"routingDecision": public_routing(stored_decision)} if stored_decision else {}),
        }
        await record(binding, outcomes, receipt)
        return receipt

    async def status(args, binding):
        handoffs = await tasks.db.call(lambda db: accepted_handoffs(db, binding.get("turnId")))
        if args.get("taskId") in handoffs:
            raise DomainError("TASK_ALREADY_HANDED_OFF", 409)
        items = await tasks.list(
            binding["owner"],
            binding["conversation"],
            for_model=True,
            task_id=args.get("taskId"),
            **({"exclude_task_ids": tuple(handoffs)} if handoffs else {}),
        )
        if handoffs and not items:
            raise DomainError("TASK_ALREADY_HANDED_OFF", 409)

        def annotate(db):
            turn = row(
                db, "SELECT created_ms,trigger_kind FROM turns WHERE id=?", (binding.get("turnId"),)
            )
            for item in items:
                if item.get("contextExcluded") or not item.get("intent_json"):
                    continue
                intent = json.loads(item["intent_json"])
                item["executor"] = intent["executor"]
                if item.get("privateResult"):
                    continue
                attempt = item.get("latestAttempt") or {}
                if args.get("taskId") and item["state"] == "waiting_user" and attempt.get("runId"):
                    review = current_review_evidence(db, item, attempt["runId"])
                    if review is not None:
                        item["reviewEvidence"] = review
                if args.get("includeResult") is True and attempt.get("runId"):
                    report = row(
                        db,
                        "SELECT result_json FROM task_attempts WHERE id=? AND task_id=? AND task_revision=?",
                        (attempt["runId"], item["id"], item["revision"]),
                    )
                    item["executorResult"] = (
                        json.loads(report["result_json"])
                        if report and report["result_json"]
                        else None
                    )
                    if diagnostic := tool_diagnostic(
                        db, item["id"], attempt["runId"], item["revision"]
                    ):
                        item["executorToolDiagnostic"] = diagnostic
                if intent.get("target", {}).get("resourceOnly") is not True or not attempt.get(
                    "runId"
                ):
                    continue
                sources = retrieved_sources(db, item, {"id": attempt["runId"]})
                captured = max((source["retrievedMs"] for source in sources), default=None)
                completion_report = bool(turn and turn["trigger_kind"] == "completion")
                fresh = bool(turn and captured and captured >= turn["created_ms"])
                attempt["retrievalEvidence"] = {
                    "lastRetrievedMs": captured,
                    "freshForCurrentRequest": None if completion_report else fresh,
                    "forCompletionReport": completion_report,
                    "recovery": (
                        "This is a completion callback, not a new lookup request or new authorization. "
                        "Report the committed task state and source evidence; do not steer or retry from this callback."
                        if completion_report
                        else "This task is already accepted and still pending. Its completion report will arrive automatically. "
                        "Do not poll status or steer it again for this same request. Handle any other requested parts, then end this turn."
                        if item["state"]
                        not in {"succeeded", "failed", "cancelled", "interrupted", "waiting_user"}
                        else "This attempt is no longer running and has source evidence captured after the current request. "
                        "Report its actual state, verified results and remaining limitations. Do not poll or rerun it for this same request."
                        if fresh
                        else "This is stored task status, not a fresh lookup. For a new lookup request, "
                        "continue this task with task_steer at its current revision and retrieve sources again. "
                        "Cached facts may answer an explicit recap/status request only; never present them as new retrieval."
                    ),
                }
            if args.get("includeResult") is not True:
                items[:] = [
                    {
                        key: value
                        for key, value in item.items()
                        if key
                        in {
                            "id",
                            "title",
                            "revision",
                            "executor",
                            "state",
                            "origin_message_id",
                            "contextExcluded",
                            "latestAttempt",
                            "reviewEvidence",
                        }
                    }
                    for item in items
                ]
                for item in items:
                    if item.get("latestAttempt") and item["state"] == "succeeded":
                        item["latestAttempt"].pop("summary", None)
            return items

        return await tasks.db.call(annotate)

    async def progress_reply(args, binding):
        outcomes = await coverage(args, binding)

        def callback_result(db):
            callback = row(
                db,
                "SELECT j.payload_json FROM jobs j JOIN turns t ON t.id=j.aggregate_id "
                "WHERE t.id=? AND t.trigger_kind='completion' AND j.kind='turn.run'",
                (binding["turnId"],),
            )
            if not callback:
                return
            completion = json.loads(callback["payload_json"]).get("completion", {})
            if args.get("taskId") != completion.get("taskId"):
                raise DomainError("TASK_REPLY_TASK_MISMATCH", 409)
            if completion.get("state") not in {"succeeded", "failed", "waiting_user"}:
                return
            raise DomainError("TASK_RESULT_REQUIRED", 409)

        await tasks.db.call(callback_result)
        items = await status(args, binding)
        language = request_language(
            await reply_source(binding),
            args.get("language", "zh"),
            args.get("languageQuote"),
        )
        await record(binding, outcomes)
        return [dict(item, replyLanguage=language) for item in items]

    registry.add(
        Tool(
            "task_reply",
            "Answer a question asking ONLY whether ONE referenced task is finished/running. "
            "Use this instead of composing a status answer from history. Reads actual task state and delivers "
            "one short answer in the user's language, ending this turn without another model call. Call alone without a text preamble. "
            "taskId is required: resolve the referenced task from context. Never substitute a queue overview. "
            "Completion callbacks must report actual findings, file links and pending acceptance or blockers with assistant text or reply; downloadable files do not replace an outcome summary. "
            "For detailed results, explanations, raw/debug fields, mixed requests or other languages use task_status instead.",
            object_schema(
                {
                    "taskId": {"type": "string", "minLength": 1},
                    "language": {"type": "string", "enum": ["zh", "en"]},
                    "languageQuote": {
                        "type": "string",
                        "minLength": 1,
                        "description": "Only for an explicit request to reply in a different language, copy the user's exact language instruction.",
                    },
                },
                ["taskId"],
            ),
            progress_reply,
            main=True,
        )
    )

    registry.add(
        Tool(
            "task_queue_reply",
            "Answer ONLY a whole-queue question such as whether any tasks are running. Never use for one referenced task. "
            "Read current queue state and deliver a short answer, ending this turn. Call alone without a preamble. "
            "Use task_reply with taskId for a particular task; task_status for details or mixed requests.",
            object_schema(
                {
                    "language": {"type": "string", "enum": ["zh", "en"]},
                    "languageQuote": {"type": "string", "minLength": 1},
                }
            ),
            progress_reply,
            main=True,
        )
    )

    async def recall(args, binding):
        day = args.get("scope") == "day"
        day_key = args.get("dayKey")
        timezone = args.get("timezone") or memory.daily.timezone
        if day:
            from roami_agent.memory.daily import event_day
            from roami_agent.protocol.identity import now_ms

            day_key = day_key or event_day(now_ms(), timezone)
            await memory.daily.refresh(binding["owner"], day_key, timezone)
        result = await memory.recall(
            binding["owner"],
            "" if day else args["query"],
            conversation_id=binding["conversation"]
            if args.get("scope", "conversation") == "conversation"
            else None,
            project_id=args.get("projectId"),
            day_key=day_key if day else None,
            timezone=timezone if day else None,
            limit=8,
            include_global=not day,
        )
        packed, remaining = [], 6000
        for hit in result["hits"]:
            item = {
                "id": hit["id"],
                "title": hit["title"],
                "excerpt": hit["body"][:500],
                "revision": hit["revision"],
                "sourceRefs": hit["sourceRefs"],
                "scope": hit["scope"],
                "rankReason": hit["rankReason"],
            }
            size = len(encoded(item).encode())
            if size > remaining:
                result["truncated"] = True
                break
            packed.append(item)
            remaining -= size
        result["hits"] = packed
        return result

    async def recall_one(args, binding):
        hit = await memory.get(binding["owner"], args["memoryId"])
        offset = args.get("offset", 0)
        return {
            "id": hit["id"],
            "title": hit["title"],
            "body": hit["body"][offset : offset + 2000],
            "sources": hit["sources"],
            "nextOffset": offset + 2000 if len(hit["body"]) > offset + 2000 else None,
        }

    registry.add(
        Tool(
            "memory_get",
            "Read a source-backed memory in bounded pages.",
            object_schema(
                {"memoryId": {"type": "string"}, "offset": {"type": "integer", "minimum": 0}},
                ["memoryId"],
            ),
            recall_one,
            main=True,
        )
    )

    registry.add(
        Tool(
            "delegate",
            "Delegate with routing assessment and explicitExecutor (user choice or null). "
            "Host routes bounded work to native, complex work to an available professional. Source-backed user choices win; omit legacy executor. "
            "Main session targets send directly, including legacy sessions without callbacks: delivery only. "
            "Other targets return queued background_task/taskId, not completion. Task/native-branch IDs are not session IDs. "
            "Edits, additions and missing deliverables of tracked work use task_steer, even after completion; "
            "do not delegate a new task into its workspace. The original executor choice remains bound without a fresh quote. "
            "New coding tasks resolve real Roami projects; Git projects use worktrees. "
            "Recall scoped work habits; workspacePreference references active memoryId/revision/quote with optional quoted base/remote. "
            "fromMessageId forks completed checkpoints only.",
            object_schema(
                {
                    "goal": {
                        "type": "string",
                        "minLength": 1,
                        "description": "For a self-contained public lookup, use the user's question verbatim. Do not add provider checklists, result counts or source examples. Resolve missing references only when needed.",
                    },
                    "title": {
                        "type": "string",
                        "minLength": 1,
                        "maxLength": 80,
                        "description": "Short topic; keep full requirements, paths and steps in goal.",
                    },
                    "requestComplete": {
                        "type": "boolean",
                        "description": "Required for the whole user message: false while any independent part remains (including target discovery); true only on the last handoff. Never wait or poll after acceptance.",
                    },
                    "requestCoverage": coverage_schema(),
                    "routing": routing_schema(),
                    "executor": {
                        "type": "string",
                        "pattern": EXECUTOR_PATTERN,
                    },
                    "model": {"type": "string", "minLength": 1, "maxLength": 200},
                    "freeOnly": {"type": "boolean"},
                    "directory": {"type": "string", "minLength": 1, "maxLength": 2000},
                    "projectId": {"type": "string", "minLength": 1, "maxLength": 300},
                    "sessionId": {"type": "string", "minLength": 1, "maxLength": 300},
                    "target": {
                        **object_schema(
                            {
                                "kind": {
                                    "type": "string",
                                    "enum": ["project", "session", "new_session", "new_project"],
                                },
                                "projectId": {"type": "string", "minLength": 1, "maxLength": 300},
                                "sessionId": {"type": "string", "minLength": 1, "maxLength": 300},
                                "workspaceId": {"type": "string", "minLength": 1, "maxLength": 300},
                                "directory": {"type": "string", "maxLength": 2000},
                                "name": {"type": "string", "maxLength": 200},
                                "baseDir": {"type": "string", "maxLength": 2000},
                                "base": {"type": "string", "maxLength": 300},
                                "remote": {"type": "string", "maxLength": 300},
                                "nodeId": {"type": "string", "enum": ["local"]},
                                "label": {"type": "string", "maxLength": 160},
                                "archived": {"type": "boolean"},
                                "resourceOnly": {
                                    "type": "boolean",
                                    "description": "External lookup without preparing a coding workspace. Enabled Skills, MCP and CLI remain available. User-authorized local host operations use bash scope=host in Main.",
                                },
                                "state": {"type": "string", "enum": ["live"]},
                            },
                            ["kind"],
                        ),
                        "description": "Session: kind=session, exact sessionId (+nodeId/label), no directory/workspaceId/base/remote overrides. Project: kind=project, discovered projectId; workspaceId reuses work without path/base/remote overrides. New native work: kind=new_session omits directory for a private writable task directory; preserve a user-selected existing directory. Never use baseDir for new_session. Only a user-requested new project uses new_project, name (+existing absolute baseDir). Never invent IDs or paths.",
                    },
                    "fromMessageId": {"type": "string"},
                },
                ["goal", "requestComplete"],
            ),
            delegate,
            effect="write",
            main=True,
        )
    )

    async def steer_task(args, binding):
        coordination = await tasks.db.call(
            lambda db: coordination_request(
                db, binding["owner"], binding["turnId"], binding.get("leaseEpoch")
            )
        )
        if "revision" not in args:
            current = await tasks.db.call(
                lambda db: row(
                    db,
                    "SELECT COALESCE(json_extract(j.payload_json,'$.expectedRevision'),t.revision) AS revision "
                    "FROM tasks t LEFT JOIN jobs j ON j.dedupe_key=? "
                    "WHERE t.id=? AND t.owner_id=? AND t.origin_conversation_id=?",
                    (
                        "task.steer:"
                        + binding["owner"]
                        + ":"
                        + binding["turnId"]
                        + ":"
                        + binding["toolCallId"],
                        args["taskId"],
                        binding["owner"],
                        binding["conversation"],
                    ),
                )
            )
            if current is None:
                raise DomainError("TASK_NOT_FOUND", 404)
            args = dict(args, revision=current["revision"])
        outcomes = None if coordination else await coverage(args, binding, handoff=True)
        source_quote = args.get("sourceQuote")
        authorization_quote = None
        if outcomes:
            current_quote = next(item["quote"] for item in outcomes if item["status"] == "current")
            if source_quote and quote_text(source_quote) != quote_text(current_quote):
                raise DomainError("REQUEST_HANDOFF_SCOPE_REQUIRED")
            if source_quote:
                source_quote = current_quote
            authorization_quote = current_quote
        handoffs = await tasks.db.call(lambda db: accepted_handoffs(db, binding.get("turnId")))
        if args["taskId"] in handoffs and not coordination:
            raise DomainError("TASK_ALREADY_HANDED_OFF", 409)
        receipt = await tasks.revisions.request(
            binding["owner"],
            args["taskId"],
            args["text"],
            args["revision"],
            "coordination:" + coordination["id"] + ":" + args["taskId"]
            if coordination
            else binding["turnId"] + ":" + binding["toolCallId"],
            source_turn_id=binding["turnId"],
            source_conversation_id=binding["conversation"],
            source_quote=source_quote,
            authorization_quote=authorization_quote,
            source_lease_epoch=binding.get("leaseEpoch"),
        )
        result = {
            **receipt,
            "acceptedOnly": receipt["state"] in {"stopping", "applied"},
            "kind": "task_continuation",
            **({"requestComplete": args["requestComplete"]} if "requestComplete" in args else {}),
        }
        await record(binding, outcomes, result)
        return result

    registry.add(
        Tool(
            "task_steer",
            "Continue a known tracked task with additional user requirements at its actual revision. Preserves its executor and source; waits for stop proof. This cannot switch executors or use a terminal session ID. For managed swarm members, text is Main’s bounded assignment, kept separate from the original user authorization and recorded in the group/member thread. Assign only this member’s work; Main retains coordination and independent verification. An explicit sourceQuote is forwarded verbatim instead. Reuse this member for later rounds. Queue acceptance is not completion.",
            object_schema(
                {
                    "taskId": {"type": "string", "minLength": 1, "maxLength": 200},
                    "revision": {"type": "integer", "minimum": 1},
                    "requestComplete": {
                        "type": "boolean",
                        "description": "Required: applies to the ENTIRE current user message, not this task alone. false while ANY other requested part remains unhandled; true only on the final handoff. Never wait or poll for delegated work.",
                    },
                    "text": {"type": "string", "minLength": 1},
                    "sourceQuote": {
                        "type": "string",
                        "minLength": 1,
                        "description": "Exact current user wording for this task only; omit independent outcomes being handled separately. Sent verbatim to the existing executor. Do not expand merge permission into release or deployment permission.",
                    },
                    "requestCoverage": coverage_schema(),
                },
                ["taskId", "revision", "text", "requestComplete"],
            ),
            steer_task,
            main=True,
            effect="write",
        )
    )

    async def cancel_task(args, binding):
        return await tasks.cancel(binding["owner"], args["taskId"])

    registry.add(
        Tool(
            "task_cancel",
            "Cancel an owned delegated background task. This does not retract a delivered message or kill an unrelated working session.",
            object_schema(
                {"taskId": {"type": "string", "minLength": 1, "maxLength": 200}}, ["taskId"]
            ),
            cancel_task,
            effect="write",
            main=True,
        )
    )
    registry.add(
        Tool(
            "task_status",
            "Read delegated progress in this conversation. A progress question needs only state and essential blockers, not a repeated report. "
            "For Swarm acceptance, filter by exact taskId and use reviewEvidence for retained current-run artifact IDs. Full executor results are unnecessary for discovering this evidence. "
            "Use includeResult=true only when the user asks for prior detailed/full results; the stored executor report is not fresh retrieval. Tool diagnostics are timestamped historical observations, not proof of a current blocker, stopped input or business result. Optionally filter by exact taskId.",
            object_schema(
                {
                    "taskId": {"type": "string", "minLength": 1, "maxLength": 200},
                    "includeResult": {
                        "type": "boolean",
                        "description": "Return the full current-revision executor report for an explicit result/recap or raw/debug-field request; default false for progress. This adds the requested task result, not earlier conversation records; use conversation_history to restore those. Missing fields remain unknown; never infer stop/verification flags from succeeded alone.",
                    },
                }
            ),
            status,
            main=True,
        )
    )
    registry.add(
        Tool(
            "memory_search",
            "Retrieve source-backed memories only when relevant.",
            object_schema(
                {
                    "query": {"type": "string", "maxLength": 1000},
                    "scope": {"type": "string", "enum": ["conversation", "user", "day"]},
                    "projectId": {"type": "string"},
                    "dayKey": {"type": "string", "pattern": "^\\d{4}-\\d{2}-\\d{2}$"},
                    "timezone": {"type": "string", "maxLength": 100},
                },
                ["query"],
            ),
            recall,
            main=True,
        )
    )
