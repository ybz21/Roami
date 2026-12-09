"""Authenticated project Main execution configuration."""

from fastapi import Query
from pydantic import Field, StrictBool, field_validator

from roami_agent.coordinator.main_execution import main_configuration
from roami_agent.coordinator.main_review_model import configure_review_model
from roami_agent.coordinator.model_recovery import retry_after_model_change
from roami_agent.protocol.executor_kind import EXECUTOR_PATTERN, is_cli_executor
from roami_agent.protocol.http import Owner, Payload


class MainExecution(Payload):
    commandKey: str = Field(min_length=1, max_length=200)
    projectId: str | None = Field(default=None, min_length=1, max_length=200)
    expectedGeneration: int = Field(ge=0)
    executor: str = Field(pattern=EXECUTOR_PATTERN)
    model: str = Field(min_length=1, max_length=300)
    preparedLaunchKey: str = Field(min_length=1, max_length=200)
    recoverFromLaunchKey: str | None = Field(default=None, min_length=1, max_length=200)
    recoverProviderFromLaunchKey: str | None = Field(default=None, min_length=1, max_length=200)
    replaceStoppedLaunchKey: str | None = Field(default=None, min_length=1, max_length=200)

    @field_validator("executor")
    @classmethod
    def validate_executor(cls, value: str) -> str:
        if not is_cli_executor(value):
            raise ValueError("INVALID_EXECUTOR")
        return value


class MainModelSelection(Payload):
    commandKey: str = Field(min_length=1, max_length=200)
    projectId: str | None = Field(default=None, min_length=1, max_length=200)
    expectedGeneration: int = Field(ge=1)
    expectedModel: str = Field(min_length=1, max_length=300)
    model: str = Field(min_length=1, max_length=200)
    allowMetered: StrictBool = False


class RetryMain(Payload):
    commandKey: str = Field(min_length=1, max_length=200)
    projectId: str | None = Field(default=None, min_length=1, max_length=200)
    turnId: str = Field(min_length=1, max_length=200)
    modelCommandKey: str = Field(min_length=1, max_length=200)


class MainReviewModel(Payload):
    commandKey: str = Field(min_length=1, max_length=200)
    projectId: str | None = Field(default=None, min_length=1, max_length=200)
    expectedGeneration: int = Field(ge=0)
    expectedReviewRevision: int = Field(ge=0)
    model: str | None = Field(min_length=1, max_length=200)
    allowMetered: StrictBool = False


def mount_main_execution_routes(app, runtime):
    @app.get("/v1/conversations/{cid}/execution")
    async def configuration(cid: str, owner: Owner):
        return {"data": await runtime.db.call(lambda db: main_configuration(db, owner, cid))}

    @app.patch("/v1/conversations/{cid}/execution")
    @app.put("/v1/conversations/{cid}/execution")
    async def configure(cid: str, body: MainExecution, owner: Owner):
        result = await runtime.main_executions.configure(
            owner, cid, body.model_dump(exclude_unset=True)
        )
        runtime.wakeup.set()
        return {"data": result}

    @app.post("/v1/conversations/{cid}/execution/model", status_code=202)
    async def select_model(cid: str, body: MainModelSelection, owner: Owner):
        return {
            "data": await runtime.main_model_selections.request(
                owner, cid, body.model_dump(exclude_defaults=True)
            )
        }

    @app.delete("/v1/conversations/{cid}/execution/model")
    async def cancel_model(
        cid: str,
        owner: Owner,
        commandKey: str = Query(min_length=1, max_length=200),
        projectId: str | None = Query(default=None, min_length=1, max_length=200),
    ):
        return {
            "data": await runtime.main_model_selections.cancel(owner, cid, projectId, commandKey)
        }

    @app.post("/v1/conversations/{cid}/execution/model/reconcile")
    async def reconcile_model(
        cid: str,
        owner: Owner,
        commandKey: str = Query(min_length=1, max_length=200),
        projectId: str | None = Query(default=None, min_length=1, max_length=200),
    ):
        return {
            "data": await runtime.main_model_selections.reconcile(owner, cid, projectId, commandKey)
        }

    @app.post("/v1/conversations/{cid}/execution/retry", status_code=202)
    async def retry(cid: str, body: RetryMain, owner: Owner):
        result = await retry_after_model_change(
            runtime.main_executions, owner, cid, body.model_dump()
        )
        runtime.wakeup.set()
        return {"data": result}

    @app.patch("/v1/conversations/{cid}/execution/review-model")
    @app.put("/v1/conversations/{cid}/execution/review-model")
    async def review_model(cid: str, body: MainReviewModel, owner: Owner):
        return {
            "data": await configure_review_model(
                runtime.main_executions, owner, cid, body.model_dump()
            )
        }
