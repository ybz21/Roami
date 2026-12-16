"""Artifact listing, verified downloads, and attachment upload endpoints."""

from fastapi import Query, Request
from fastapi.responses import FileResponse

from roami_agent.conversation.attachments import MAX_UPLOAD_BYTES
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.http import Owner


def mount_artifact_routes(app, runtime):
    @app.get("/v1/artifacts")
    async def artifacts(
        owner: Owner,
        taskId: str | None = Query(default=None, max_length=200),
        messageId: str | None = Query(default=None, max_length=200),
        limit: int = Query(default=50, ge=1, le=100),
    ):
        return {
            "data": await runtime.artifacts.list(
                owner, task_id=taskId, message_id=messageId, limit=limit
            )
        }

    @app.post("/v1/attachments", status_code=201)
    async def upload_attachment(
        request: Request,
        owner: Owner,
        filename: str = Query(min_length=1, max_length=180),
        requestKey: str = Query(min_length=1, max_length=200),
    ):
        body = bytearray()
        async for chunk in request.stream():
            if len(body) + len(chunk) > min(
                MAX_UPLOAD_BYTES, runtime.artifacts.max_bytes or MAX_UPLOAD_BYTES
            ):
                raise DomainError("ATTACHMENT_SIZE_LIMIT", 413)
            body.extend(chunk)
        return {"data": await runtime.attachments.upload(owner, filename, requestKey, bytes(body))}

    @app.delete("/v1/attachments/{aid}")
    async def remove_attachment(aid: str, owner: Owner):
        return {"data": await runtime.attachments.remove_draft(owner, aid)}

    @app.get("/v1/artifacts/{artifact_id}")
    async def artifact(artifact_id: str, owner: Owner):
        return {"data": await runtime.artifacts.get(owner, artifact_id)}

    @app.get("/v1/artifacts/{artifact_id}/content")
    async def artifact_content(artifact_id: str, owner: Owner):
        reference, path = await runtime.artifacts.verified_path(owner, artifact_id)
        return FileResponse(
            path,
            media_type=reference["mimeType"],
            filename=reference["name"],
            content_disposition_type="attachment",
            headers={
                "Cache-Control": "no-store",
                "X-Content-Type-Options": "nosniff",
                "Content-Security-Policy": "sandbox allow-downloads; default-src 'none'",
            },
        )

    @app.delete("/v1/artifacts/{artifact_id}")
    async def delete_artifact(artifact_id: str, owner: Owner):
        return {"data": await runtime.artifacts.delete(owner, artifact_id)}
