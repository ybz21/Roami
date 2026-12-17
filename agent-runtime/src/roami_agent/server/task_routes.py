"""Task lifecycle, native session, resource control, and internal report routes."""

from fastapi import Query, Request

from roami_agent.protocol.http import (
    CancelTask,
    CloseTaskSession,
    ConfirmTask,
    CreateNativeSession,
    CreateTask,
    Owner,
    ReconcileTask,
    RenameNativeSession,
    Report,
    SessionReport,
    SteerTask,
)


def mount_task_routes(app, runtime, *, socket_auth=None):
    @app.get("/v1/task-list")
    async def task_list(
        owner: Owner,
        conversationId: str | None = None,
        limit: int = Query(20, ge=1, le=50),
        before: str | None = Query(None, max_length=200),
        filter: str = "all",
    ):
        return {
            "data": await runtime.tasks.page(
                owner, conversationId, before=before, limit=limit, state_filter=filter
            )
        }

    @app.get("/v1/tasks")
    async def tasks(owner: Owner, conversationId: str | None = None):
        return {"data": await runtime.tasks.list(owner, conversationId)}

    @app.post("/v1/native-sessions", status_code=202)
    async def create_native_session(body: CreateNativeSession, owner: Owner):
        target = {"kind": "new_session"}
        if body.directory is not None:
            target["directory"] = body.directory
        if body.env:
            target["env"] = dict(body.env)
        task = await runtime.tasks.create(
            owner,
            None,
            body.task,
            key=body.requestKey,
            executor="native",
            model=body.model,
            free_only=body.freeOnly,
            target=target,
            record_intent=False,
            standalone=True,
            title=body.title or None,
            startup_prompt=body.startupPrompt,
            session_id=body.sessionId,
        )
        detail = await runtime.tasks.get(owner, task["id"])
        native = detail["task"]["nativeSession"]
        runtime.wakeup.set()
        return {
            "data": {
                "session": "roami:" + native["id"],
                "nativeSessionId": native["id"],
                "taskId": task["id"],
                "conversationId": native["conversationId"],
                "label": body.title,
                "model": body.model,
                "freeOnly": body.freeOnly,
            }
        }

    @app.get("/v1/native-sessions")
    async def native_sessions(owner: Owner, projectId: str | None = None):
        return {"data": await runtime.native_sessions.list(owner, project_id=projectId)}

    @app.get("/v1/native-sessions/{session_id}")
    async def native_session(session_id: str, owner: Owner):
        return {"data": await runtime.native_sessions.get(owner, session_id)}

    @app.patch("/v1/native-sessions/{session_id}")
    async def rename_native_session(session_id: str, body: RenameNativeSession, owner: Owner):
        return {
            "data": await runtime.native_sessions.update(
                owner,
                session_id,
                name=body.name,
                model=body.model,
                free_only=body.freeOnly,
                has_name="name" in body.model_fields_set,
                has_model="model" in body.model_fields_set,
                has_free_only="freeOnly" in body.model_fields_set,
            )
        }

    @app.get("/v1/native-sessions/{session_id}/conversation")
    async def native_conversation(
        session_id: str,
        owner: Owner,
        before: int | None = Query(None, ge=1),
        limit: int = Query(80, ge=1, le=200),
    ):
        return {
            "data": await runtime.native_sessions.conversation(
                owner, session_id, before=before, limit=limit
            )
        }

    @app.get("/v1/native-sessions/{session_id}/events")
    async def native_events(
        session_id: str,
        owner: Owner,
        after: int = Query(0, ge=0),
        limit: int = Query(100, ge=1, le=200),
    ):
        return {"data": await runtime.native_sessions.events(owner, session_id, after, limit)}

    @app.get("/v1/tasks/{task_id}")
    async def task_detail(task_id: str, owner: Owner):
        return {"data": await runtime.tasks.get(owner, task_id)}

    @app.get("/v1/tasks/{task_id}/conversation")
    async def task_conversation(task_id: str, owner: Owner, runId: str | None = None):
        return {"data": await runtime.tasks.conversation(owner, task_id, runId)}

    @app.get("/v1/tasks/{task_id}/activities")
    async def task_activities(task_id: str, owner: Owner):
        return {"data": await runtime.tasks.activities(owner, task_id)}

    @app.get("/v1/tasks/{task_id}/activities/{activity_id}")
    async def task_activity_detail(task_id: str, activity_id: str, owner: Owner):
        return {"data": await runtime.tasks.activities(owner, task_id, activity_id)}

    @app.post("/v1/tasks", status_code=202)
    async def create_task(body: CreateTask, owner: Owner):
        result = await runtime.tasks.create(
            owner,
            body.conversationId,
            body.goal,
            key=body.requestKey,
            parent_task_id=body.parentTaskId,
            executor=body.executor,
            model=body.model,
            free_only=body.freeOnly,
            target=body.target,
            from_message_id=body.fromMessageId,
            record_intent=True,
        )
        runtime.wakeup.set()
        return {"data": result}

    @app.post("/v1/tasks/{task_id}/steer", status_code=202)
    async def steer_task(task_id: str, body: SteerTask, owner: Owner):
        result = await runtime.tasks.revisions.request(
            owner, task_id, body.text, body.revision, body.requestKey
        )
        runtime.wakeup.set()
        return {"data": result}

    @app.get("/v1/tasks/{task_id}/steering/{operation_id}")
    async def steering(task_id: str, operation_id: str, owner: Owner):
        return {"data": await runtime.tasks.revisions.get(owner, task_id, operation_id)}

    @app.post("/v1/tasks/{task_id}/close-session")
    async def close_task_session(task_id: str, body: CloseTaskSession, owner: Owner):
        result = await runtime.task_sessions.request(owner, task_id, body.revision, body.runId)
        runtime.wakeup.set()
        return {"data": result}

    @app.post("/v1/tasks/{task_id}/cancel")
    async def cancel_task(task_id: str, owner: Owner, body: CancelTask | None = None):
        result = await runtime.tasks.cancel(
            owner, task_id, expected_revision=body.revision if body else None
        )
        runtime.wakeup.set()
        return {"data": result}

    @app.get("/v1/tasks/{task_id}/resources")
    async def task_resources(task_id: str, owner: Owner):
        return {"data": await runtime.controls.task(owner, task_id)}

    @app.get("/v1/resources/{resource_id}")
    async def resource_control(resource_id: str, owner: Owner):
        return {"data": await runtime.controls.get(owner, resource_id)}

    @app.post("/v1/resources/{resource_id}/pause")
    async def pause_resource(resource_id: str, owner: Owner):
        return {"data": await runtime.controls.pause(owner, resource_id)}

    @app.post("/v1/resources/{resource_id}/resume")
    async def resume_resource(resource_id: str, owner: Owner):
        return {"data": await runtime.controls.resume(owner, resource_id)}

    @app.post("/v1/tasks/{task_id}/reconcile")
    async def reconcile_task(task_id: str, body: ReconcileTask, owner: Owner):
        from roami_agent.dispatch.task_confirmation import reconcile_task as reconcile_task_run

        return {
            "data": await reconcile_task_run(
                runtime.dispatch, owner, task_id, body.revision, body.runId
            )
        }

    @app.post("/v1/tasks/{task_id}/verify")
    async def verify_task(task_id: str, body: ConfirmTask, owner: Owner):
        return {
            "data": await runtime.dispatch.confirm(
                owner,
                task_id,
                body.accepted,
                revision=body.revision,
                run_id=body.runId,
                evidence=body.evidence,
            )
        }

    # Go never forwards /internal/*; local callers share the OS user's private socket.
    @app.post("/internal/session-dispatches/{dispatch_id}/reply")
    async def session_reply(dispatch_id: str, body: SessionReport, owner: Owner):
        result = await runtime.session_dispatches.report(
            owner, dispatch_id, body.model_dump(exclude_none=True)
        )
        runtime.wakeup.set()
        return {"data": result}

    @app.post("/internal/report")
    async def report(body: Report, owner: Owner, request: Request):
        result = await runtime.tasks.report(
            owner,
            body.taskId,
            body.runId,
            body.revision,
            body.result,
            authenticated_host=socket_auth is not None and socket_auth.is_host(request),
        )
        runtime.wakeup.set()
        return {"data": result}
