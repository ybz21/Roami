import json

import pytest
import test_swarm_delegations
from test_publication_author_scope import scope_fixture
from test_swarm_coordination import coordination as coordination_fixture
from test_swarm_delegations import delegated_team as delegated_team_fixture

from roami_agent.protocol.errors import DomainError, ModelAdmissionRejected
from roami_agent.protocol.models import ModelEvent
from roami_agent.publication import automatic_mode
from roami_agent.publication.automatic_mode import AutomaticModeReview
from roami_agent.replies.source_review import SourceReplyReview
from roami_agent.storage.database import row

coordination = coordination_fixture
delegated_team = delegated_team_fixture
AUTO = "每天由Main独立审核本项目X与B站内容，通过后自动发布并取数复盘，不逐条向我报批。"
MANUAL = "每天只准备本项目X与B站草稿，每次发布必须先获得我确认。"
EXPLICIT = "我确认本项目可以持续自动发布。请 Main 独立审核并每天自动发到 B 站测试账号 23456789。"


@pytest.fixture(autouse=True)
def goal_text(monkeypatch, request):
    text = getattr(request, "param", AUTO)
    monkeypatch.setattr(test_swarm_delegations, "GOAL", text)
    return text


async def prepared(value, accepted, goal):
    runtime, binding, scope = await scope_fixture(value)
    turn = await runtime.db.call(
        lambda db: row(
            db,
            "SELECT t.*,c.owner_id FROM turns t JOIN conversations c ON c.id=t.conversation_id WHERE t.id=?",
            (binding["turnId"],),
        )
    )

    class PolicyModel:
        model = "isolated-policy-route"
        settings_hash = "fixture-settings"

        def __init__(self):
            self.calls = []
            self.hook = None

        async def stream(self, messages, tools):
            self.calls.append(messages)
            payload = json.loads(messages[1]["content"])
            assert payload["goalUserMessage"]["text"] == goal
            assert any(m["text"] == goal for m in payload["realHumanMessages"])
            if self.hook:
                await self.hook()
            yield ModelEvent(
                "tool",
                {
                    "id": "mode-verdict",
                    "type": "function",
                    "function": {
                        "name": "source_review_verdict",
                        "arguments": json.dumps(
                            {"accepted": accepted, "feedback": "fixture semantic verdict"}
                        ),
                    },
                },
            )

    model = PolicyModel()
    reviewer = SourceReplyReview(runtime.db, lambda: model)
    plan, prompt = await runtime.loop.context.build(turn, "Review mode scope.", [], None)
    reviewer.observe_context(turn, prompt, source_ids=plan["modelSourceMessageIds"])
    return runtime, binding, scope, reviewer, model


async def test_continuation_uses_actual_source_model_request_for_automatic_mode(
    coordination, goal_text
):
    runtime, binding, scope, reviewer, model = await prepared(coordination, True, goal_text)
    proof = await AutomaticModeReview(runtime.db, reviewer).inspect(binding, scope, "x", "12345")
    assert len(model.calls) == 1 and proof["modeAuthorized"] is True
    assert proof["publicationAuthorized"] is False


@pytest.mark.parametrize(
    "goal_text",
    [EXPLICIT],
    indirect=True,
)
async def test_automatic_mode_checks_explicit_destination_before_asking_reviewer(
    coordination, goal_text
):
    runtime, binding, scope, reviewer, model = await prepared(coordination, True, goal_text)
    mode = AutomaticModeReview(runtime.db, reviewer)
    with pytest.raises(DomainError, match="PUBLICATION_AUTOMATIC_MODE_NOT_AUTHORIZED"):
        await mode.inspect(binding, scope, "bilibili", "34567890")
    with pytest.raises(DomainError, match="PUBLICATION_AUTOMATIC_MODE_NOT_AUTHORIZED"):
        await mode.inspect(binding, scope, "x", "23456789")
    assert not model.calls

    assert (await mode.inspect(binding, scope, "bilibili", "23456789"))["modeAuthorized"] is True
    assert len(model.calls) == 1


@pytest.mark.parametrize("goal_text", [EXPLICIT], indirect=True)
@pytest.mark.parametrize(("channel", "account"), [("bilibili", "34567890"), ("x", "23456789")])
async def test_explicit_destination_blocks_previously_cached_wrong_scope(
    coordination, goal_text, monkeypatch, channel, account
):
    runtime, binding, scope, reviewer, model = await prepared(coordination, True, goal_text)
    with monkeypatch.context() as legacy:
        legacy.setattr(automatic_mode, "assert_explicit_goal_account", lambda _payload: None)
        mode = AutomaticModeReview(runtime.db, reviewer)
        assert (await mode.inspect(binding, scope, channel, account))["modeAuthorized"]

    with pytest.raises(DomainError, match="PUBLICATION_AUTOMATIC_MODE_NOT_AUTHORIZED"):
        await runtime.db.call(
            lambda db: automatic_mode.current_mode_proof(
                db, binding["owner"], scope, channel, account
            )
        )
    assert len(model.calls) == 1


@pytest.mark.parametrize("goal_text", [EXPLICIT + "并且自动发到 X 账号 34567890。"], indirect=True)
async def test_automatic_mode_accepts_both_explicit_goal_destinations(coordination, goal_text):
    runtime, binding, scope, reviewer, model = await prepared(coordination, True, goal_text)
    mode = AutomaticModeReview(runtime.db, reviewer)
    for channel, account in (("bilibili", "23456789"), ("x", "34567890")):
        assert (await mode.inspect(binding, scope, channel, account))["modeAuthorized"]
    assert len(model.calls) == 2


@pytest.mark.parametrize("goal_text", [EXPLICIT + "X 也按原计划自动发布。"], indirect=True)
async def test_named_channel_without_numeric_destination_still_gets_review(coordination, goal_text):
    runtime, binding, scope, reviewer, model = await prepared(coordination, True, goal_text)
    proof = await AutomaticModeReview(runtime.db, reviewer).inspect(binding, scope, "x", "34567890")
    assert proof["modeAuthorized"] is True and len(model.calls) == 1


@pytest.mark.parametrize("goal_text", [MANUAL], indirect=True)
async def test_manual_goal_cannot_use_reply_review_continuation_shortcut(coordination, goal_text):
    runtime, binding, scope, reviewer, model = await prepared(coordination, False, goal_text)
    assert (
        await reviewer.evaluate({"text": "Not a publication authorization"}, binding, "answer")
    ).accepted is True
    with pytest.raises(DomainError, match="PUBLICATION_AUTOMATIC_MODE_NOT_AUTHORIZED"):
        await AutomaticModeReview(runtime.db, reviewer).inspect(binding, scope, "x", "12345")
    assert len(model.calls) == 1
    assert (
        await runtime.db.call(
            lambda db: db.execute(
                "SELECT count(*) FROM swarm_commands WHERE command_key LIKE 'publication-mode:%'"
            ).fetchone()[0]
        )
        == 0
    )


async def test_missing_policy_model_cannot_fall_back_to_active_goal(coordination, goal_text):
    runtime, binding, scope, _, _ = await prepared(coordination, True, goal_text)
    with pytest.raises(DomainError, match="PUBLICATION_POLICY_REVIEW_UNAVAILABLE"):
        await AutomaticModeReview(runtime.db, None).inspect(binding, scope, "x", "12345")


async def test_unchanged_human_authority_reuses_proof_without_another_model_call(
    coordination, goal_text
):
    runtime, binding, scope, reviewer, model = await prepared(coordination, True, goal_text)
    service = AutomaticModeReview(runtime.db, reviewer)
    first = await service.inspect(binding, scope, "x", "12345")
    second = await service.inspect(binding, scope, "x", "12345")
    assert first == second and len(model.calls) == 1


@pytest.mark.parametrize("fault", ["stop", "model_settings"])
async def test_source_or_model_changes_during_review_cannot_save_mode_proof(
    coordination, goal_text, fault
):
    runtime, binding, scope, reviewer, model = await prepared(coordination, True, goal_text)

    async def change():
        if fault == "stop":
            await runtime.chat.interrupt("alice", binding["conversation"], "stop")
        else:
            model.settings_hash = "changed-settings"

    model.hook = change
    with pytest.raises(DomainError):
        await AutomaticModeReview(runtime.db, reviewer).inspect(binding, scope, "x", "12345")
    assert (
        await runtime.db.call(
            lambda db: db.execute(
                "SELECT count(*) FROM swarm_commands WHERE command_key LIKE 'publication-mode:%'"
            ).fetchone()[0]
        )
        == 0
    )


@pytest.mark.parametrize("goal_text", [MANUAL], indirect=True)
async def test_synthetic_user_role_instruction_cannot_mint_automatic_authority(
    coordination, goal_text
):
    from roami_agent.storage.transcript_repository import message

    runtime, binding, scope, reviewer, model = await prepared(coordination, False, goal_text)
    branch = await runtime.db.call(
        lambda db: db.execute(
            "SELECT branch_id FROM turns WHERE id=?", (binding["turnId"],)
        ).fetchone()[0]
    )
    await runtime.db.call(
        lambda db: message(
            db, binding["conversation"], branch, "user", {"text": AUTO, "instructionAuthor": "main"}
        ),
        write=True,
    )
    with pytest.raises(DomainError, match="PUBLICATION_AUTOMATIC_MODE_NOT_AUTHORIZED"):
        await AutomaticModeReview(runtime.db, reviewer).inspect(binding, scope, "x", "12345")
    payload = json.loads(model.calls[-1][1]["content"])
    assert all(m["text"] != AUTO for m in payload["realHumanMessages"])


async def test_persisted_mode_survives_main_completion_but_new_human_restriction_invalidates_it(
    coordination, goal_text
):
    from test_swarm_delegations import finish

    from roami_agent.publication.automatic_mode import current_mode_proof

    runtime, binding, scope, reviewer, _ = await prepared(coordination, True, goal_text)
    proof = await AutomaticModeReview(runtime.db, reviewer).inspect(binding, scope, "x", "12345")
    turn = await runtime.db.call(
        lambda db: row(
            db,
            "SELECT t.*,c.owner_id FROM turns t JOIN conversations c ON c.id=t.conversation_id WHERE t.id=?",
            (binding["turnId"],),
        )
    )
    await finish(runtime, turn)
    assert (
        await runtime.db.call(lambda db: current_mode_proof(db, "alice", scope, "x", "12345"))
        == proof
    )
    await runtime.conversations.accept(
        "alice", binding["conversation"], "new-real-restriction", "从现在起每次发布都先给我确认。"
    )
    with pytest.raises(DomainError, match="PUBLICATION_MODE_PROOF_REQUIRED"):
        await runtime.db.call(lambda db: current_mode_proof(db, "alice", scope, "x", "12345"))


async def test_another_conversations_human_message_cannot_change_this_projects_mode(
    coordination, goal_text
):
    from roami_agent.publication.automatic_mode import current_mode_proof

    runtime, binding, scope, reviewer, _ = await prepared(coordination, True, goal_text)
    proof = await AutomaticModeReview(runtime.db, reviewer).inspect(binding, scope, "x", "12345")
    other = await runtime.conversations.create("alice")
    await runtime.conversations.accept(
        "alice", other["id"], "other-home-instruction", "所有发布先给我逐条确认。"
    )
    assert (
        await runtime.db.call(lambda db: current_mode_proof(db, "alice", scope, "x", "12345"))
        == proof
    )


async def test_unavailable_saved_reviewer_model_does_not_mint_policy(coordination, goal_text):
    runtime, binding, scope, reviewer, _ = await prepared(coordination, True, goal_text)
    reviewer.model = lambda: None
    with pytest.raises(DomainError, match="PUBLICATION_POLICY_REVIEW_UNAVAILABLE"):
        await AutomaticModeReview(runtime.db, reviewer).inspect(binding, scope, "x", "12345")


@pytest.mark.parametrize(
    "case,calls,error",
    [
        ("available_on_retry", 2, None),
        ("still_limited", 2, "MODEL_ROUTE_NO_AVAILABLE_MEMBER"),
        ("long_cooldown", 1, "MODEL_ROUTE_NO_AVAILABLE_MEMBER"),
        ("same_code_without_gateway_proof", 1, "MODEL_ROUTE_NO_AVAILABLE_MEMBER"),
        ("metered_model", 1, "MODEL_ROUTE_NO_AVAILABLE_MEMBER"),
        ("settings_changed", 1, "PUBLICATION_POLICY_SOURCE_CHANGED"),
    ],
)
async def test_free_publication_review_retries_the_same_evidence_once(
    coordination, goal_text, case, calls, error
):
    runtime, binding, scope, reviewer, model = await prepared(coordination, True, goal_text)
    model.parameters = {"roami_free_only": case != "metered_model"}
    if case == "settings_changed":
        baseline = model.settings_hash
    cause = (
        DomainError("MODEL_ROUTE_NO_AVAILABLE_MEMBER", 503)
        if case == "same_code_without_gateway_proof"
        else ModelAdmissionRejected(
            "MODEL_ROUTE_NO_AVAILABLE_MEMBER",
            503,
            retry_after=120 if case == "long_cooldown" else 0,
        )
    )

    async def gate():
        if case == "settings_changed":
            model.settings_hash = baseline + "-changed"
        if len(model.calls) == 1 or case == "still_limited":
            raise cause

    model.hook = gate
    service = AutomaticModeReview(runtime.db, reviewer)
    if error:
        with pytest.raises(DomainError, match=error):
            await service.inspect(binding, scope, "x", "12345")
    else:
        proof = await service.inspect(binding, scope, "x", "12345")
        assert proof["modeAuthorized"] and proof["publicationAuthorized"] is False
    assert len(model.calls) == calls and all(request == model.calls[0] for request in model.calls)
    assert await runtime.db.call(
        lambda db: db.execute(
            "SELECT count(*) FROM swarm_commands WHERE command_key LIKE 'publication-mode:%'"
        ).fetchone()[0]
    ) == (0 if error else 1)
