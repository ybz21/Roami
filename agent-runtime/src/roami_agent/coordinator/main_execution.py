"""Project Main provider bindings keep the existing conversation and team identity."""

import json
import logging
import re
import sqlite3
from copy import copy

from roami_agent.conversation.idle import assert_main_idle
from roami_agent.coordinator.main import assert_main_identity, main_receipt_scope
from roami_agent.coordinator.main_model_selection import (
    expedite_route_retry,
    main_model_selection_status,
    pending_model_selection,
)
from roami_agent.coordinator.main_review_model import main_review_route
from roami_agent.coordinator.native_main import NativeMain
from roami_agent.coordinator.settled_route_recovery import (
    current_provider_route_wait,
    recover_route_wait,
    recovery_candidates,
)
from roami_agent.dispatch.swarm_provider_generations import (
    require_member_provider_available,
    validate_prepared_member,
)
from roami_agent.dispatch.turn_binding_recovery import recover_turn_binding
from roami_agent.executors.targets import TargetDirectory
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.executor_kind import is_cli_executor
from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.providers.native_revival import (
    MISSING,
    assert_revival_safe,
    revival_notice,
)
from roami_agent.storage.context_admission import assert_context_admitted
from roami_agent.storage.database import event, row, rows
from roami_agent.storage.external_action_reconciliation import turn_has_reconciliation_evidence
from roami_agent.storage.swarm_group_replies import sources as group_chat_sources
from roami_agent.storage.swarm_repository import group, receipt
from roami_agent.storage.transcript_repository import owned

log = logging.getLogger(__name__)
MAIN_LAUNCH_KEY = re.compile(
    r"project-main:([a-f0-9]{32}):[a-f0-9]{24}(?::retry-([1-9][0-9]{0,18}))?"
)

_UNSUBMITTED_FAILURE_CODES = (
    "('CODING_EXECUTOR_UNAVAILABLE','SESSION_RECOVERY_EXPLICITLY_CLOSED',"
    "'SESSION_BINDING_UNAVAILABLE')"
)

# Only proven pre-launch failures can be skipped when replacing a sealed session.
_BLOCKS_STOPPED_REPLACEMENT = f"""(
    newer.state != 'failed' OR newer.finished_ms IS NULL
    OR NOT EXISTS (SELECT 1 FROM events e WHERE e.turn_id=newer.id AND e.kind='turn.failed'
        AND json_extract(e.payload_json,'$.error') IN {_UNSUBMITTED_FAILURE_CODES})
    OR EXISTS (SELECT 1 FROM events e WHERE e.turn_id=newer.id AND (
        e.kind IN ('turn.native_delivery','capability.started','capability.completed',
            'turn.deferred','turn.completed','turn.interrupted')
        OR (e.kind='turn.failed' AND COALESCE(json_extract(e.payload_json,'$.error'),'')
            NOT IN {_UNSUBMITTED_FAILURE_CODES})
    ))
    OR EXISTS (SELECT 1 FROM messages m WHERE m.turn_id=newer.id AND m.role!='user'
        AND NOT (m.role='assistant' AND m.content_json='{{"text":""}}'))
    OR EXISTS (SELECT 1 FROM prompt_manifests p WHERE p.turn_id=newer.id AND (
        json_extract(p.parts_json,'$.timing.firstTextMs') IS NOT NULL
        OR json_extract(p.parts_json,'$.responseMessageId') IS NOT NULL
        OR (json_type(p.parts_json,'$.timing.providerEvents')='array'
            AND json_array_length(json_extract(p.parts_json,'$.timing.providerEvents'))>0)
    ))
    OR EXISTS (SELECT 1 FROM tool_calls x WHERE x.turn_id=newer.id)
    OR EXISTS (SELECT 1 FROM session_dispatches d WHERE d.turn_id=newer.id)
    OR EXISTS (SELECT 1 FROM action_intents i WHERE i.created_turn_id=newer.id)
    OR EXISTS (SELECT 1 FROM action_versions v WHERE v.created_turn_id=newer.id)
    OR EXISTS (SELECT 1 FROM action_reviews r WHERE r.turn_id=newer.id)
)"""


def _assert_stopped_replacement_turns(
    db, conversation, binding, replaced_turn_id, *, has_completed_key_seal
):
    cid = conversation["id"]
    if replaced_turn_id is not None:
        replaced = row(
            db,
            "SELECT created_ms,rowid FROM turns WHERE id=? AND conversation_id=? AND branch_id=? "
            "AND state IN ('completed','failed','interrupted','cancelled')",
            (replaced_turn_id, cid, conversation["active_branch_id"]),
        )
        if not replaced:
            raise DomainError("PROJECT_MAIN_REPLACEMENT_REQUIRES_STOP", 409)
        newer_turns = "(newer.created_ms,newer.rowid)>(?,?)"
        cutoff = (replaced["created_ms"], replaced["rowid"])
    else:
        newer_turns = "(newer.created_ms>=? OR newer.finished_ms>?)"
        cutoff = (binding["created_ms"], binding["created_ms"])

    blocks = _BLOCKS_STOPPED_REPLACEMENT if has_completed_key_seal else "1"
    for turn in db.execute(
        f"SELECT newer.id,{blocks} AS blocks_replacement FROM turns newer "
        f"WHERE newer.conversation_id=? AND {newer_turns}",
        (cid, *cutoff),
    ):
        if turn["blocks_replacement"] or turn_has_reconciliation_evidence(db, turn["id"]):
            raise DomainError("PROJECT_MAIN_REPLACEMENT_REQUIRES_STOP", 409)


class NeedMainPreparation(Exception):
    pass


def main_binding(db, owner, cid):
    return row(
        db,
        "SELECT p.*,m.project_id FROM coordinator_providers p LEFT JOIN project_mains m "
        "ON m.owner_id=p.owner_id AND m.conversation_id=p.conversation_id "
        "WHERE p.owner_id=? AND p.conversation_id=? ORDER BY p.generation DESC LIMIT 1",
        (owner, cid),
    )


def native_binding(value):
    binding = dict(value)
    binding["binding"] = json.loads(binding.pop("binding_json"))
    return binding


def project_main_session_ids(db, owner, swarm):
    return [
        item["session_id"]
        for item in rows(
            db,
            "SELECT session_id FROM coordinator_providers WHERE owner_id=? AND conversation_id=?",
            (owner, swarm["mainConversationId"]),
        )
    ]


def require_project_provider_available(db, session_id, provider_id):
    if row(
        db,
        "SELECT 1 FROM coordinator_providers WHERE session_id=? OR provider_id=?",
        (session_id, provider_id),
    ):
        raise DomainError("SWARM_PROVIDER_ALREADY_BOUND", 409)


class NativeMainModelCommands:
    def __init__(self, binding):
        self.model = binding["model"]
        self.executor = binding["executor"]
        self.session_id = binding["session_id"]

    def check_model(self, model):
        if model and model not in {self.model, "roami-claude/" + self.model}:
            raise DomainError("PROJECT_MAIN_MODEL_CONFLICT", 409)

    def check_compact(self):
        raise DomainError("PROJECT_MAIN_NATIVE_COMMAND_REQUIRED", 409)


def conversation_model_binding(db, owner, cid):
    binding = main_binding(db, owner, cid)
    return NativeMainModelCommands(binding) if binding is not None else None


def main_configuration(db, owner, cid):
    project = row(
        db,
        "SELECT project_id FROM project_mains WHERE owner_id=? AND conversation_id=?",
        (owner, cid),
    )
    assert_main_identity(db, owner, cid, project["project_id"] if project else None)
    value = main_binding(db, owner, cid)
    config = (
        {"generation": 0, "executor": "roami", "conversationId": cid}
        if value is None
        else {
            "generation": value["generation"],
            "executor": value["executor"],
            "model": value["model"],
            "conversationId": cid,
            "sessionId": value["session_id"],
        }
    )
    if project and value:
        config["projectId"] = project["project_id"]
    if selection := pending_model_selection(db, cid):
        config["modelSelection"] = main_model_selection_status(selection)
    if review := main_review_route(db, owner, cid):
        config["reviewRoute"] = review
    return config


class MainExecutions:
    def __init__(self, database, settings, executor, *, capabilities=None, scope_provider=None):
        self.db, self.settings, self.executor = database, settings, executor
        self.capabilities = capabilities
        self.scope_provider = scope_provider

    async def configure(self, owner, cid, spec):
        if not is_cli_executor(spec.get("executor")):
            raise DomainError("INVALID_EXECUTOR")
        project = spec.get("projectId")
        provider_source = spec.get("recoverProviderFromLaunchKey")
        replace_source = spec.get("replaceStoppedLaunchKey")
        if replace_source and (provider_source or spec.get("recoverFromLaunchKey")):
            raise DomainError("PROJECT_MAIN_REPLACEMENT_REQUIRES_STOP", 409)
        if provider_source and spec.get("recoverFromLaunchKey"):
            raise DomainError("PROJECT_MAIN_PROVIDER_RECOVERY_UNCONFIRMED", 409)

        def prior(db):
            assert_main_identity(db, owner, cid, project)

            def pending():
                raise NeedMainPreparation

            return receipt(
                db,
                owner,
                spec["commandKey"],
                {"mainConversationId": cid, **spec},
                pending,
                scope=main_receipt_scope(project, cid),
            )

        try:
            return await self.db.call(prior)
        except NeedMainPreparation:
            pass
        if self.executor is None:
            raise DomainError("SWARM_PREPARATION_UNAVAILABLE", 409)
        proof = await self.executor.command("prepared", "--key", spec["preparedLaunchKey"])
        workspace = (
            await self.scope_provider.workspace(("project", project))
            if project and self.scope_provider
            else await TargetDirectory(self.settings).project_workspace(project)
            if project
            else proof.get("workspace") or {}
        )
        directory = workspace.get("directory")
        if not directory:
            raise DomainError("SWARM_PREPARATION_UNCONFIRMED", 409)
        validate_prepared_member(spec, proof, directory)
        original = recovery = provider_turn = replaced_turn_id = None
        has_completed_key_seal = False
        if replace_source or provider_source or spec.get("recoverFromLaunchKey"):
            original = await self.db.call(lambda db: main_binding(db, owner, cid))
        if replace_source:
            replaced_turn_id, has_completed_key_seal = await self.stopped_replacement(
                original, spec, proof
            )
        elif provider_source:
            provider_turn = await self.provider_recovery(original, spec, proof)
        elif proof.get("recoveredFrom"):
            raise DomainError("PROJECT_MAIN_PROVIDER_RECOVERY_UNCONFIRMED", 409)
        elif spec.get("recoverFromLaunchKey"):
            recovery = await self.context_rejection(original, spec, workspace["directory"])

        def write(db):
            assert_main_identity(db, owner, cid, project)

            def apply():
                conversation = owned(db, owner, cid)
                if pending_model_selection(db, cid):
                    raise DomainError("PROJECT_MAIN_MODEL_SELECTION_PENDING", 409)
                # Queued turns resolve the provider after admission; running turns already own it.
                if not replace_source:
                    assert_main_idle(
                        db, conversation, allow_queued=bool(recovery or provider_source)
                    )
                if (
                    not provider_source
                    and spec["expectedGeneration"]
                    and row(
                        db,
                        "SELECT id FROM swarm_groups WHERE owner_id=? AND conversation_id=? AND archived=0 AND paused=0",
                        (owner, cid),
                    )
                ):
                    raise DomainError("SWARM_MIGRATION_REQUIRES_PAUSE", 409)
                current = main_binding(db, owner, cid)
                generation = current["generation"] if current else 0
                if generation != spec["expectedGeneration"]:
                    raise DomainError("PROJECT_MAIN_GENERATION_CHANGED", 409)
                if current and (
                    not (recovery or provider_source or replace_source) or original != current
                ):
                    raise DomainError("PROJECT_MAIN_REPLACEMENT_REQUIRES_STOP", 409)
                if replace_source:
                    _assert_stopped_replacement_turns(
                        db,
                        conversation,
                        original,
                        replaced_turn_id,
                        has_completed_key_seal=has_completed_key_seal,
                    )
                    assert_main_idle(db, conversation)
                    if row(
                        db,
                        "SELECT 1 FROM turns WHERE conversation_id=? AND state IN ('queued','running') LIMIT 1",
                        (cid,),
                    ):
                        raise DomainError("MAIN_BUSY", 409)
                    assert_revival_safe(db, cid, original["session_id"])
                resume_route_wait = False
                if provider_turn:
                    source_turn, retry_generation, result = provider_turn
                    terminal = row(
                        db,
                        "SELECT id FROM turns WHERE id=? AND conversation_id=? AND branch_id=? "
                        "AND state IN ('completed','failed','interrupted','cancelled')",
                        (source_turn, cid, conversation["active_branch_id"]),
                    )
                    if not terminal:
                        resume_route_wait = current_provider_route_wait(
                            db, conversation, source_turn, retry_generation, result
                        )
                        if not resume_route_wait:
                            raise DomainError("PROJECT_MAIN_PROVIDER_RECOVERY_UNCONFIRMED", 409)
                if recovery is not None:
                    turn_id, refusal = recovery
                    if not row(
                        db,
                        "SELECT id FROM turns WHERE id=? AND conversation_id=? AND branch_id=? "
                        "AND state='failed' AND finished_ms>=?",
                        (turn_id, cid, conversation["active_branch_id"], refusal["finishedMs"]),
                    ):
                        raise DomainError("PROJECT_MAIN_CONTEXT_REJECTION_UNCONFIRMED", 409)
                binding = proof["sessionBinding"]
                require_member_provider_available(
                    db,
                    proof["sessionId"],
                    binding["providerConversationId"],
                    launch_key=proof["launchKey"],
                )
                if provider_source:
                    if row(
                        db,
                        "SELECT 1 FROM coordinator_providers WHERE session_id=? OR launch_key=?",
                        (proof["sessionId"], proof["launchKey"]),
                    ):
                        raise DomainError("SWARM_PROVIDER_ALREADY_BOUND", 409)
                else:
                    require_project_provider_available(
                        db, proof["sessionId"], binding["providerConversationId"]
                    )
                db.execute(
                    "INSERT INTO coordinator_providers VALUES(?,?,?,?,?,?,?,?,?,?)",
                    (
                        owner,
                        cid,
                        generation + 1,
                        spec["executor"],
                        spec["model"],
                        proof["launchKey"],
                        proof["sessionId"],
                        binding["providerConversationId"],
                        encoded(binding),
                        now_ms(),
                    ),
                )
                if resume_route_wait:
                    expedite_route_retry(db, current)
                result = main_configuration(db, owner, cid)
                details = {**result}
                if recovery:
                    details["previousContextRejection"] = recovery[1]
                if provider_source:
                    details["recoveredFrom"] = provider_source
                if replace_source:
                    details["replacedFrom"] = replace_source
                event(
                    db,
                    cid,
                    "project.main.execution.changed",
                    details,
                )
                return result

            return receipt(
                db,
                owner,
                spec["commandKey"],
                {"mainConversationId": cid, **spec},
                apply,
                scope=main_receipt_scope(project, cid),
            )

        return await self.db.call(write, write=True)

    async def stopped_replacement(self, original, spec, proof) -> tuple[str | None, bool]:
        code = "PROJECT_MAIN_REPLACEMENT_REQUIRES_STOP"
        source_key = spec["replaceStoppedLaunchKey"]
        if (
            not original
            or spec["expectedGeneration"] < 1
            or original["generation"] != spec["expectedGeneration"]
            or proof.get("recoveredFrom")
            or proof["sessionId"] == original["session_id"]
            or proof["sessionBinding"]["providerConversationId"] == original["provider_id"]
        ):
            raise DomainError(code, 409)
        native = NativeMain(native_binding(original), {}, self.executor.command)

        async def settled_status(key):
            try:
                status = await self.executor.command("status", "--key", key)
                if not isinstance(status, dict) or not isinstance(
                    status.get("sessionBinding"), dict
                ):
                    raise DomainError(code, 409)
                native.verify(status)
            except (DomainError, OSError, TimeoutError) as exc:
                raise DomainError(code, 409) from exc
            result = status.get("result")
            if (
                not isinstance(result, dict)
                or result.get("state") not in ("succeeded", "failed", "cancelled")
                or result.get("state") != status.get("state")
                or result.get("inputStopped") is not True
                or result.get("outcomeKnown") is not True
            ):
                raise DomainError(code, 409)
            return status

        origin_status = await settled_status(original["launch_key"])
        has_completed_key_seal = bool(origin_status.get("closedCompletedKey"))
        latest_key = origin_status.get("closedCompletedKey") or original["launch_key"]
        if origin_status.get("sessionClosed") is not True or source_key != latest_key:
            raise DomainError(code, 409)
        if latest_key == original["launch_key"]:
            return None, has_completed_key_seal
        launch = MAIN_LAUNCH_KEY.fullmatch(latest_key)
        if not launch:
            raise DomainError(code, 409)
        await settled_status(latest_key)
        return launch[1], has_completed_key_seal

    async def provider_recovery(self, original, spec, proof):
        source_key = spec["recoverProviderFromLaunchKey"]
        if (
            not original
            or original["generation"] != spec["expectedGeneration"]
            or not is_cli_executor(original["executor"])
            or original["executor"] != spec["executor"]
            or proof.get("recoveredFrom") != source_key
            or proof["sessionId"] == original["session_id"]
        ):
            raise DomainError("PROJECT_MAIN_PROVIDER_RECOVERY_UNCONFIRMED", 409)
        launch = MAIN_LAUNCH_KEY.fullmatch(source_key)
        if not launch and source_key != original["launch_key"]:
            raise DomainError("PROJECT_MAIN_PROVIDER_RECOVERY_UNCONFIRMED", 409)
        existing = json.loads(original["binding_json"])
        rebinding = proof["sessionBinding"]
        if any(
            not existing.get(field) or rebinding.get(field) != existing[field]
            for field in (
                "providerConversationId",
                "hostProof",
                "directory",
                "directoryProof",
                "providerHome",
                "providerHomeProof",
            )
        ) or rebinding.get("providerHomeExplicit") != existing.get("providerHomeExplicit"):
            raise DomainError("PROJECT_MAIN_PROVIDER_RECOVERY_UNCONFIRMED", 409)
        terminal = await self.executor.command("status", "--key", source_key)
        NativeMain({**original, "binding": existing}, {}, self.executor.command).verify(terminal)
        result = terminal.get("result")
        if (
            not isinstance(result, dict)
            or result.get("state") not in {"succeeded", "failed", "cancelled"}
            or result.get("state") != terminal.get("state")
            or result.get("inputStopped") is not True
            or result.get("outcomeKnown") is not True
        ):
            raise DomainError("PROJECT_MAIN_PROVIDER_RECOVERY_UNCONFIRMED", 409)
        return (launch[1], int(launch[2] or 0) + 1, result) if launch else None

    async def context_rejection(self, original, spec, directory):
        key = spec["recoverFromLaunchKey"]
        launch = MAIN_LAUNCH_KEY.fullmatch(key)
        if (
            not launch
            or not original
            or original["generation"] != spec["expectedGeneration"]
            or original["executor"] != "claude"
            or original["executor"] != spec["executor"]
            or original["model"] != spec["model"]
        ):
            raise DomainError("PROJECT_MAIN_CONTEXT_REJECTION_UNCONFIRMED", 409)
        proof = await self.executor.command("prepared", "--key", original["launch_key"])
        validate_prepared_member(
            {**spec, "preparedLaunchKey": original["launch_key"]}, proof, directory
        )
        native = {**original, "binding": json.loads(original["binding_json"])}
        NativeMain(native, {}, self.executor.command).verify(
            {"session": proof["sessionId"], "sessionBinding": proof["sessionBinding"]}
        )
        refusal = proof.get("contextRejection")
        digest = refusal.get("stopEvidenceSha256") if isinstance(refusal, dict) else None
        if (
            not isinstance(refusal, dict)
            or refusal.get("launchKey") != key
            or refusal.get("code") != "CLAUDE_COMPACTION_INPUT_REJECTED"
            or not isinstance(digest, str)
            or not re.fullmatch(r"[a-f0-9]{64}", digest)
            or type(refusal.get("finishedMs")) is not int
            or refusal["finishedMs"] <= 0
        ):
            raise DomainError("PROJECT_MAIN_CONTEXT_REJECTION_UNCONFIRMED", 409)
        return launch[1], refusal

    async def revive(self, original, turn, reason=MISSING):
        owner, cid = turn["owner_id"], turn["conversation_id"]

        def check(db):
            active = row(
                db,
                "SELECT 1 FROM turns t JOIN conversations c ON c.id=t.conversation_id "
                "AND c.active_branch_id=t.branch_id WHERE t.id=? AND t.conversation_id=? "
                "AND c.owner_id=? AND c.deleted_ms IS NULL AND t.state='running' AND t.lease_epoch=?",
                (turn["id"], cid, owner, turn["lease_epoch"]),
            )
            current = main_binding(db, owner, cid)
            if not active or current != original or pending_model_selection(db, cid):
                raise DomainError("SESSION_RECOVERY_BINDING_CONFLICT", 409)
            assert_context_admitted(db, turn)
            assert_revival_safe(db, cid, original["session_id"])
            return [
                group(db, owner, item["id"])
                for item in rows(
                    db,
                    "SELECT id FROM swarm_groups WHERE owner_id=? AND conversation_id=? "
                    "AND archived=0 ORDER BY id",
                    (owner, cid),
                )
            ]

        def bind(db, proof, _teams, *, rebuilt):
            session, binding = proof["sessionId"], proof["sessionBinding"]
            provider_id = binding["providerConversationId"]
            require_member_provider_available(
                db, session, provider_id, launch_key=proof["launchKey"]
            )
            if rebuilt:
                require_project_provider_available(db, session, provider_id)
            db.execute(
                "INSERT INTO coordinator_providers VALUES(?,?,?,?,?,?,?,?,?,?)",
                (
                    owner,
                    cid,
                    original["generation"] + 1,
                    original["executor"],
                    original["model"],
                    proof["launchKey"],
                    session,
                    provider_id,
                    encoded(binding),
                    now_ms(),
                ),
            )
            configuration = main_configuration(db, owner, cid)
            if rebuilt:
                configuration["replacedFrom"] = original["launch_key"]
            event(db, cid, "project.main.execution.changed", configuration)
            return main_binding(db, owner, cid)

        try:
            current = await recover_turn_binding(
                self.db,
                self.executor.command,
                original,
                check=check,
                bind=bind,
                target="main",
                reason=reason,
            )
        except (DomainError, OSError, TimeoutError) as exc:
            code = getattr(exc, "code", "SESSION_RECOVERY_UNAVAILABLE")

            def notice(db):
                if main_binding(db, owner, cid) == original:
                    revival_notice(db, owner, cid, original, code)

            await self.db.call(notice, write=True)
            raise DomainError(code, 409) from exc
        return current

    async def loop_for(self, loop, turn):
        owner, cid = turn["owner_id"], turn["conversation_id"]
        binding, review = await self.db.call(
            lambda db: (main_binding(db, owner, cid), main_review_route(db, owner, cid))
        )
        if not binding and not review:
            return loop
        selected = copy(loop)
        if review and review["model"] is not None and selected.reply_reviewer is not None:
            selected.review_route = (review["model"], review["freeOnly"])
        if not binding:
            return selected
        original = binding
        binding = native_binding(binding)

        def chat_context(db):
            posts = group_chat_sources(db, turn)
            if len(posts) == 1:
                return {"swarmId": posts[0]["swarm_id"], "groupChatPostId": posts[0]["id"]}
            teams = rows(
                db,
                "SELECT id FROM swarm_groups WHERE owner_id=? AND conversation_id=? "
                "AND archived=0 LIMIT 2",
                (owner, cid),
            )
            return {"swarmId": teams[0]["id"]} if len(teams) == 1 else {}

        chat = await self.db.call(chat_context)

        async def revive(_binding, reason):
            nonlocal binding, original
            original = await self.revive(original, turn, reason)
            binding = native_binding(original)
            return binding

        async def observe_delivery(launch_key, state):
            def write(db):
                current = main_binding(db, turn["owner_id"], turn["conversation_id"])
                if not current or current["generation"] != binding["generation"]:
                    return
                active = row(
                    db,
                    "SELECT 1 FROM turns t JOIN conversations c ON c.id=t.conversation_id "
                    "AND c.active_branch_id=t.branch_id WHERE t.id=? AND c.id=? AND t.state='running' "
                    "AND t.lease_epoch=? AND c.deleted_ms IS NULL",
                    (turn["id"], turn["conversation_id"], turn["lease_epoch"]),
                )
                key = f"native-delivery:{launch_key}:{turn['lease_epoch']}:{state}"
                if active and not row(db, "SELECT 1 FROM events WHERE event_key=?", (key,)):
                    event(
                        db,
                        turn["conversation_id"],
                        "turn.native_delivery",
                        {"state": state, "leaseEpoch": turn["lease_epoch"]},
                        turn_id=turn["id"],
                        key=key,
                    )

            try:
                await self.db.call(write, write=True)
            except (DomainError, OSError, sqlite3.Error):
                log.debug("Native delivery observation could not be recorded", exc_info=True)

        selected.model = NativeMain(
            binding,
            {**turn, **chat},
            self.executor.command,
            capabilities=self.capabilities,
            delivery=observe_delivery,
            revive=revive,
        )
        return selected

    async def recover_settled_route_waits(self):
        for turn in await self.db.call(recovery_candidates):
            try:
                await self._recover_settled_route_wait(turn)
            except (DomainError, OSError, TimeoutError):
                log.debug("Original Main route wait could not be recovered", exc_info=True)

    async def _recover_settled_route_wait(self, turn):
        owner, cid = turn["owner_id"], turn["conversation_id"]
        binding = await self.db.call(lambda db: main_binding(db, owner, cid))
        if not binding or binding["executor"] != "claude":
            return
        proof = await self.executor.command("prepared", "--key", binding["launch_key"])
        if (
            proof.get("ready") is not True
            or proof.get("executor") != binding["executor"]
            or proof.get("configuredModel") != binding["model"]
            or proof.get("launchKey") != binding["launch_key"]
            or not isinstance(proof.get("sessionBinding"), dict)
            or not proof.get("routeRefusal")
        ):
            return
        model = NativeMain(native_binding(binding), turn, self.executor.command)
        model.verify({"session": proof.get("sessionId"), "sessionBinding": proof["sessionBinding"]})
        await self.db.call(
            lambda db: (
                main_binding(db, owner, cid) == binding
                and recover_route_wait(db, turn["id"], model, proof)
            ),
            write=True,
        )
