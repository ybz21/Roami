from typing import Annotated, Literal

from fastapi import Header
from pydantic import BaseModel, ConfigDict, Field, model_validator

from roami_agent.protocol.executor_kind import EXECUTOR_PATTERN

Owner = Annotated[str, Header(alias="X-Roami-Owner", min_length=1, max_length=200)]


class Payload(BaseModel):
    model_config = ConfigDict(extra="forbid")


class CreateConversation(Payload):
    requestKey: str | None = Field(default=None, min_length=1, max_length=200)
    title: str = Field(default="New conversation", max_length=200)


class CreateNativeSession(Payload):
    requestKey: str = Field(min_length=1, max_length=200)
    sessionId: str | None = Field(default=None, pattern=r"^[0-9]{8}T[0-9]{9}Z-[a-f0-9]{12}$")
    title: str = Field(default="", max_length=80)
    task: str = Field(default="", max_length=100_000)
    startupPrompt: str = Field(default="", max_length=100_000)
    directory: str | None = None
    env: (
        dict[
            Annotated[str, Field(pattern=r"^[A-Za-z_][A-Za-z0-9_]{0,63}$")],
            Annotated[str, Field(max_length=1024)],
        ]
        | None
    ) = Field(default=None, max_length=32)
    model: str | None = Field(default=None, min_length=1, max_length=200)
    freeOnly: bool = False


class RenameNativeSession(Payload):
    name: str | None = Field(default=None, min_length=1, max_length=200)
    model: str | None = Field(default=None, max_length=300)
    freeOnly: bool | None = None


class CancelTask(Payload):
    revision: int | None = Field(default=None, ge=1)


class SendMessage(Payload):
    requestKey: str = Field(min_length=1, max_length=200)
    text: str = Field(default="", max_length=100_000)
    attachmentIds: list[Annotated[str, Field(min_length=1, max_length=200)]] = Field(
        default_factory=list, max_length=6
    )


class Compact(Payload):
    requestKey: str = Field(min_length=1, max_length=200)
    focus: str = Field(default="", max_length=2000)


class ReadCursor(Payload):
    eventId: int = Field(ge=0)


class Fork(Payload):
    messageId: str


class CreateTask(Payload):
    freeOnly: bool = False
    requestKey: str = Field(min_length=1, max_length=200)
    conversationId: str
    goal: str = Field(min_length=1)
    executor: str = Field(default="native", pattern=EXECUTOR_PATTERN)
    model: str | None = Field(default=None, min_length=1, max_length=300)
    target: dict | None = None
    fromMessageId: str | None = None
    parentTaskId: str | None = None


class Report(Payload):
    taskId: str
    runId: str
    revision: int = Field(ge=1)
    result: dict


class Proactive(Payload):
    conversationId: str
    text: str = Field(min_length=1, max_length=30_000)
    source: str = Field(min_length=1, max_length=100)
    dedupeKey: str = Field(min_length=1, max_length=200)
    priority: Literal["normal", "attention"] = "normal"


class SessionQuestionOption(Payload):
    label: str = Field(min_length=1, max_length=160)
    description: str = Field(default="", max_length=300)


class SessionQuestion(Payload):
    prompt: str = Field(min_length=1, max_length=1000)
    options: list[SessionQuestionOption] = Field(min_length=2, max_length=4)


class SessionReport(Payload):
    key: str = Field(min_length=1, max_length=200)
    status: Literal["progress", "blocked", "completed", "failed"]
    summary: str = Field(min_length=1, max_length=8000)
    question: SessionQuestion | None = None

    @model_validator(mode="after")
    def valid_report(self):
        if not self.key.strip() or not self.summary.strip():
            raise ValueError("empty report")
        if self.question:
            labels = [o.label.strip() for o in self.question.options]
            if (
                self.status != "blocked"
                or not self.question.prompt.strip()
                or any(not label for label in labels)
                or len(set(labels)) != len(labels)
            ):
                raise ValueError("invalid report question")
        return self


class Confirm(Payload):
    accepted: bool


class ConfirmMemory(Confirm):
    expectedCurrentId: str | None = Field(default=None, max_length=200)


class ConfirmTask(Confirm):
    evidence: dict | None = None
    revision: int | None = Field(default=None, ge=1)
    runId: str | None = Field(default=None, min_length=1, max_length=200)


class ReconcileTask(Payload):
    revision: int = Field(ge=1)
    runId: str = Field(min_length=1, max_length=200)


class SaveMemory(Payload):
    title: str = Field(max_length=200)
    body: str = Field(min_length=1, max_length=20_000)
    sourceMessageId: str
    kind: Literal["fact", "decision", "preference", "summary"] = "fact"
    projectId: str | None = None
    conversationId: str | None = None
    taskId: str | None = None
    dayKey: str | None = None


class SteerTask(Payload):
    requestKey: str = Field(min_length=1, max_length=200)
    revision: int = Field(ge=1)
    text: str = Field(min_length=1)


class CreateReminder(Payload):
    requestKey: str = Field(min_length=1, max_length=200)
    conversationId: str
    text: str = Field(min_length=1)
    whenMs: int | None = Field(default=None, ge=0, le=8_000_000_000_000, strict=True)
    afterSeconds: int | None = Field(default=None, ge=1, le=2_678_400, strict=True)
    dailyAt: str | None = Field(default=None, min_length=5, max_length=5)
    timezone: str = Field(default="UTC", min_length=1, max_length=100)
    kind: Literal["reminder", "daily_brief"] = "reminder"


class NotificationPreferences(Payload):
    settings: dict


class DeliveryReceipt(Payload):
    claimToken: str = Field(min_length=1, max_length=200)
    outcome: dict


class CloseTaskSession(Payload):
    revision: int = Field(ge=1)
    runId: str = Field(min_length=1, max_length=200)


class InboundMessageItem(Payload):
    message_id: str = Field(min_length=1, max_length=200)
    account_id: str = Field(min_length=1, max_length=200)
    platform: str = Field(min_length=1, max_length=64)
    chat_id: str = Field(min_length=1, max_length=200)
    chat_name: str = Field(default="", max_length=200)
    chat_type: str = Field(default="p2p", max_length=32)
    sender_id: str = Field(default="", max_length=200)
    sender_name: str = Field(default="", max_length=200)
    direction: str = Field(default="inbound", max_length=32)
    text: str = Field(default="", max_length=20_000)
    read_state: str = Field(default="", max_length=32)
    via_agent: str = Field(default="", max_length=200)
    created_at_ms: int = Field(default=0, ge=0)


class InboundEvent(Payload):
    eventUid: str = Field(min_length=1, max_length=200)
    sourcePlugin: str = Field(min_length=1, max_length=100)
    ruleId: str = Field(min_length=1, max_length=100)
    ruleVersion: str = Field(default="v1", max_length=32)
    triggerMode: Literal["immediate", "unread_delayed", "digest"] = "immediate"
    requestedAction: Literal["notify", "draft_reply", "auto_reply", "spawn_task"] = "notify"
    effectiveAction: Literal["notify", "draft_reply", "auto_reply", "spawn_task"] = "notify"
    messages: list[InboundMessageItem] = Field(min_length=1, max_length=50)
    hint: str = Field(default="", max_length=2000)
