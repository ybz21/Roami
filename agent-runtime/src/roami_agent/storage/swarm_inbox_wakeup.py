"""Deliver current selected-member questions to their original delegated Main."""

import json

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.control_retry import defer_control
from roami_agent.storage.database import row
from roami_agent.storage.swarm_coordination import enqueue
from roami_agent.storage.swarm_delegations import current_delegation
from roami_agent.storage.swarm_state_machine import (
    current_handoffs,
    reconcile_team_handoffs,
    settle_handoffs,
)

KIND = "swarm.inbox.wakeup"


def queue_post(db, team, post_id):
    inbox = row(
        db,
        "SELECT id FROM swarm_inbox WHERE post_id=? AND main_conversation_id=?",
        (post_id, team["conversation_id"]),
    )
    if not inbox:
        return None
    try:
        delegation = current_delegation(db, team["owner_id"], team["id"], allow_paused=True)
    except DomainError:
        return None
    if not current_handoffs(db, delegation, inbox_id=inbox["id"], limit=1, unfrozen=False):
        return None
    key = "swarm.inbox.wakeup:" + delegation["id"] + ":" + str(inbox["id"])
    db.execute(
        "INSERT OR IGNORE INTO jobs(id,kind,aggregate_id,dedupe_key,payload_json,state,available_ms) "
        "VALUES(?,?,?,?,?,'queued',?)",
        (
            identity(),
            KIND,
            team["id"],
            key,
            encoded(
                {"swarmId": team["id"], "delegationId": delegation["id"], "inboxId": inbox["id"]}
            ),
            now_ms(),
        ),
    )
    return row(db, "SELECT id FROM jobs WHERE dedupe_key=?", (key,))["id"]


def advance(db, job_id):
    job = row(db, "SELECT * FROM jobs WHERE id=? AND kind=?", (job_id, KIND))
    if not job or job["state"] not in {"queued", "running", "done"}:
        raise DomainError("SWARM_INBOX_WAKEUP_NOT_CURRENT", 409)
    payload = json.loads(job["payload_json"])
    if job["state"] == "done":
        return payload

    def finish(**outcome):
        result = {**payload, **outcome}
        db.execute(
            "UPDATE jobs SET state='done',payload_json=? WHERE id=?", (encoded(result), job_id)
        )
        return result

    team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (payload["swarmId"],))
    if not team or team["archived"]:
        return finish(skipped="team_unavailable")
    try:
        delegation = current_delegation(
            db, team["owner_id"], team["id"], payload["delegationId"], allow_paused=True
        )
    except DomainError as exc:
        return finish(skipped=exc.code)
    settle_handoffs(db, team["id"])
    reconcile_team_handoffs(db, delegation)
    if not current_handoffs(db, delegation, inbox_id=payload["inboxId"], limit=1, unfrozen=False):
        return finish(skipped="source_not_current")
    frozen = row(
        db,
        "SELECT b.id AS batchId,b.turn_id AS turnId FROM swarm_coordination_inputs i "
        "JOIN swarm_coordination_batches b ON b.id=i.batch_id WHERE i.inbox_id=?",
        (payload["inboxId"],),
    )
    if frozen:
        return finish(**frozen, handled=False)
    try:
        batch = enqueue(db, team["owner_id"], team["id"])
    except DomainError as exc:
        if exc.code not in {"MAIN_BUSY", "MAIN_WAITING_USER", "SWARM_COORDINATION_PAUSED"}:
            return finish(skipped=exc.code)
        waiting = exc.code
    else:
        included = row(
            db,
            "SELECT batch_id FROM swarm_coordination_inputs WHERE inbox_id=?",
            (payload["inboxId"],),
        )
        if included:
            return finish(**batch, handled=False)
        waiting = "bounded_backlog"
    defer_control(db, job)
    return {**payload, "waiting": waiting}
