import asyncio
import re

NATIVE_ADMISSION_DEFERRED = frozenset({"SESSION_NOT_IDLE", "SESSION_WORKSPACE_OCCUPIED"})


class DomainError(Exception):
    def __init__(self, code: str, status: int = 400):
        self.code, self.status = code, status
        super().__init__(code)


class TaskVerificationRecorded(DomainError):
    def __init__(self, verification):
        self.verification = verification
        super().__init__("TASK_NOT_WAITING_VERIFICATION", 409)


class ArtifactReviewRequired(DomainError):
    def __init__(self, artifacts):
        self.artifacts = artifacts
        super().__init__("SWARM_ARTIFACT_REVIEW_REQUIRED", 409)


class GoalWorkUnsettled(DomainError):
    def __init__(self, work):
        self.work = work
        super().__init__("SWARM_GOAL_WORK_UNSETTLED", 409)


class ToolInputError(DomainError):
    def __init__(self, code, *, schema, recovery):
        super().__init__(code)
        self.schema, self.recovery = schema, recovery


class ModelAdmissionRejected(DomainError):
    """The trusted model transport rejected the request without returning model output."""

    def __init__(self, code, status=400, *, retry_after=None):
        super().__init__(code, status)
        self.retry_after = retry_after


class NativeRouteUnavailable(DomainError):
    """The native attempt was refused before submission or settled without output or tools."""

    def __init__(self, code, stop_evidence):
        super().__init__(code, 503)
        self.stop_evidence = stop_evidence


class ToolPreflightError(DomainError):
    """An unavailable dependency prevents starting the tool action."""


class ToolFinalizationRequired(ToolPreflightError):
    """An unchanged blocker allows reporting existing evidence, but no further tools."""


class ToolCancellation(asyncio.CancelledError):
    def __init__(self, *, input_stopped, native_action_stop=None):
        super().__init__()
        self.input_stopped = input_stopped is True
        self.native_action_stop = native_action_stop


def public_error_code(value):
    return (
        value if isinstance(value, str) and re.fullmatch(r"[A-Z][A-Z0-9_]{0,100}", value) else None
    )
