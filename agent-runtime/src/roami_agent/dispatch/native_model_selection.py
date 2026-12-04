"""Reconcile a native model control against its existing launch and provider."""

import json
import re

from roami_agent.dispatch.swarm_provider_generations import validate_prepared_member
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.providers.native_conversation import NativeConversation
from roami_agent.storage.database import row

MAX_MODEL_SELECTION_ATTEMPTS = 5
CANCELLED = "MODEL_SELECTION_CANCELLED"
PERMANENT_SELECTION_ERRORS = {
    "SESSION_MODEL_SELECTION_ORIGIN_UNCONFIRMED",
    "SESSION_BINDING_UNAVAILABLE",
    "INVALID_SESSION_MODEL_SELECTION",
}
BEFORE_INPUT = {"SESSION_MODEL_SELECTION_TARGET_UNCONFIRMED", "SESSION_MODEL_PICKER_NOT_OPENED"}


def claim_model_selection(db, job_id, kind):
    current = row(
        db,
        "SELECT * FROM jobs WHERE id=? AND kind=? AND state='queued' AND available_ms<=?",
        (job_id, kind, now_ms()),
    )
    if current:
        return row(
            db,
            "UPDATE jobs SET attempts=attempts+1,available_ms=? WHERE id=? RETURNING *",
            (now_ms() + 60_000, current["id"]),
        )
    return None


def selection_outcome(operation, code, *, before_input=False):
    attempts = operation["attempts"]
    binding_unavailable = before_input and code != "WRITER_BUSY"
    first_attempt = attempts == 1 and operation["state"] == "queued"
    if not before_input and code in BEFORE_INPUT:
        return "rejected"
    if first_attempt and (binding_unavailable or code in PERMANENT_SELECTION_ERRORS):
        return "rejected"
    if (
        operation["state"] == "failed"
        or attempts >= MAX_MODEL_SELECTION_ATTEMPTS
        or binding_unavailable
    ):
        return "unconfirmed"
    return "pending"


def save_selection_observation(db, operation, value, code, outcome):
    if not model_selection_still_claimed(db, operation):
        return False
    value["reason"] = code
    if outcome == "unconfirmed":
        value["reconciliationRequired"] = True
    else:
        value.pop("reconciliationRequired", None)
    db.execute(
        "UPDATE jobs SET state=?,payload_json=? WHERE id=?",
        ("queued" if outcome == "pending" else "failed", encoded(value), operation["id"]),
    )
    return True


def model_selection_job(db, key):
    job = row(db, "SELECT * FROM jobs WHERE dedupe_key=?", (key,))
    if not job:
        raise DomainError("MODEL_SELECTION_NOT_FOUND", 404)
    return job


def cancel_unclaimed_selection(db, job):
    if job["state"] != "queued":
        if json.loads(job["payload_json"]).get("reconciliationRequired"):
            raise DomainError("MODEL_SELECTION_ALREADY_DISPATCHED", 409)
        return job
    # After a claim the native picker may have acted. Keep its reconciliation fence.
    if job["attempts"]:
        raise DomainError("MODEL_SELECTION_ALREADY_DISPATCHED", 409)
    value = json.loads(job["payload_json"])
    value["reason"] = CANCELLED
    return row(
        db,
        "UPDATE jobs SET state='failed',payload_json=? WHERE id=? RETURNING *",
        (encoded(value), job["id"]),
    )


def model_selection_still_claimed(db, operation):
    return row(
        db,
        "SELECT id FROM jobs WHERE id=? AND state=? AND attempts=? "
        "AND (state!='failed' OR json_extract(payload_json,'$.reconciliationRequired')=1)",
        (operation["id"], operation["state"], operation["attempts"]),
    )


def selection_request(operation, value):
    spec = value["request"]
    return {
        "key": operation["dedupe_key"],
        "preparedFrom": value["launchKey"],
        "expectedModel": spec["expectedModel"],
        "model": spec["model"],
        **({"allowMetered": True} if spec.get("allowMetered") else {}),
    }


async def select_bound_model(command, prior, request, unconfirmed, *, observe=False):
    selected = await command(
        "observe-model" if observe else "select-model", "--file", "-", spec=request
    )
    prepared = await command("prepared", "--key", request["preparedFrom"])
    proof = selected.get("proof")
    digest = proof.get("sourceSha256") if isinstance(proof, dict) else None
    if (
        any(selected.get(key) != value for key, value in request.items())
        or selected.get("allowMetered", False) is not request.get("allowMetered", False)
        or selected.get("sessionId") != prior["session_id"]
        or selected.get("providerConversationId") != prior["provider_id"]
        or not isinstance(digest, str)
        or not re.fullmatch(r"[a-f0-9]{64}", digest)
    ):
        raise DomainError(unconfirmed, 409)
    binding = json.loads(prior["binding_json"])
    validate_prepared_member(
        {"preparedLaunchKey": prior["launch_key"], "executor": "claude", "model": request["model"]},
        prepared,
        binding["directory"],
    )
    NativeConversation({**prior, "binding": binding}, {}, command).verify(
        {"session": prepared["sessionId"], "sessionBinding": prepared["sessionBinding"]}
    )
    return selected
