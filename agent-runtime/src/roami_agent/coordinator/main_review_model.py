"""Store the project Main's explicit Gateway route for independent reviews."""

from roami_agent.conversation.idle import assert_main_idle
from roami_agent.coordinator.main import assert_main_identity, main_receipt_scope
from roami_agent.protocol.errors import DomainError
from roami_agent.providers.gateway_model_directory import require_gateway_model
from roami_agent.storage.database import event, row
from roami_agent.storage.swarm_repository import receipt
from roami_agent.storage.transcript_repository import owned


class ValidateReviewModel(Exception):
    pass


def main_review_route(db, owner, cid):
    current = row(
        db,
        "SELECT revision,model,free_only FROM coordinator_review_models WHERE owner_id=? AND conversation_id=?",
        (owner, cid),
    )
    if current:
        return {
            "revision": current["revision"],
            "model": current["model"],
            "freeOnly": bool(current["free_only"]),
        }


async def configure_review_model(executions, owner, cid, spec):
    from roami_agent.coordinator.main_execution import main_binding

    project = spec.get("projectId")
    model = spec["model"]
    opt_in = spec.get("allowMetered", False)

    def apply_receipt(db, apply):
        assert_main_identity(db, owner, cid, project)
        return receipt(
            db,
            owner,
            spec["commandKey"],
            {"mainConversationId": cid, **spec},
            apply,
            scope=main_receipt_scope(project, cid),
        )

    def pending():
        raise ValidateReviewModel

    try:
        return await executions.db.call(lambda db: apply_receipt(db, pending))
    except ValidateReviewModel:
        pass
    if model is not None:
        await require_gateway_model(
            executions.settings.model_gateway_socket, model, allow_metered=opt_in
        )
    elif opt_in:
        raise DomainError("INVALID_MODEL_CONFIG")

    def write(db):
        def apply():
            current = main_binding(db, owner, cid)
            generation = current["generation"] if current else 0
            if generation != spec["expectedGeneration"]:
                raise DomainError("PROJECT_MAIN_GENERATION_CHANGED", 409)
            assert_main_idle(db, owned(db, owner, cid), allow_queued=True)
            if row(db, "SELECT id FROM turns WHERE conversation_id=? AND state='running'", (cid,)):
                raise DomainError("MAIN_BUSY", 409)
            old = main_review_route(db, owner, cid)
            revision = old["revision"] if old else 0
            if revision != spec["expectedReviewRevision"]:
                raise DomainError("PROJECT_MAIN_REVIEW_MODEL_CHANGED", 409)
            value = {"revision": revision + 1, "model": model, "freeOnly": not opt_in}
            db.execute(
                "INSERT INTO coordinator_review_models(owner_id,conversation_id,model,free_only,revision) "
                "VALUES(?,?,?,?,?) ON CONFLICT(conversation_id) DO UPDATE SET "
                "model=excluded.model,free_only=excluded.free_only,revision=excluded.revision",
                (owner, cid, model, int(not opt_in), value["revision"]),
            )
            event(db, cid, "project.main_review_model.changed", value)
            return value

        return apply_receipt(db, apply)

    return await executions.db.call(write, write=True)
