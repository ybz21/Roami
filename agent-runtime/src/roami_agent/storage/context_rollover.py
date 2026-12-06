"""Versioned member checkpoints and bounded replay of admitted context."""

import hashlib

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.context_admission import assert_context_admitted
from roami_agent.storage.database import row


def digest(*parts):
    return hashlib.sha256(encoded(parts).encode()).hexdigest()


def branch_version(db, owner, branch_id):
    return row(
        db,
        "SELECT b.*,v.memory_epoch FROM branches b JOIN conversations c ON c.id=b.conversation_id "
        "JOIN owner_versions v ON v.owner_id=c.owner_id WHERE c.owner_id=? AND c.deleted_ms IS NULL "
        "AND b.id=? AND c.active_branch_id=b.id",
        (owner, branch_id),
    )


def source_range(source):
    return {"count": len(source), "first": source[0]["id"], "last": source[-1]["id"]}


def checkpoint_branch(db, owner, checkpoint):
    branch = branch_version(db, owner, checkpoint["branch_id"])
    if (
        checkpoint["invalidated_ms"] is not None
        or not branch
        or branch["epoch"] != checkpoint["source_epoch"]
        or branch["memory_epoch"] != checkpoint["memory_epoch"]
    ):
        return None
    return branch


def admit(db, owner, branch_id, turn_id=None):
    turn = row(
        db,
        "SELECT * FROM turns WHERE branch_id=? AND (? IS NULL OR id=?) ORDER BY rowid DESC LIMIT 1",
        (branch_id, turn_id, turn_id),
    )
    if not turn:
        raise DomainError("ROLLOVER_SOURCE_UNAVAILABLE", 409)
    assert_context_admitted(db, dict(turn, owner_id=owner))


def save_checkpoint(db, member, branch, source, source_sha256, evidence_level):
    ident, stamp = identity(), now_ms()
    db.execute(
        "INSERT INTO context_rollover_checkpoints(id,member_id,generation,branch_id,source_epoch,"
        "memory_epoch,source_sha256,source_range,evidence_level,created_ms,updated_ms) "
        "VALUES(?,?,?,?,?,?,?,?,?,?,?)",
        (
            ident,
            member["id"],
            member["execution_generation"],
            branch["id"],
            branch["epoch"],
            branch["memory_epoch"],
            source_sha256,
            encoded(source_range(source)),
            evidence_level,
            stamp,
            stamp,
        ),
    )
    return row(db, "SELECT * FROM context_rollover_checkpoints WHERE id=?", (ident,))


def invalidate(db, ident):
    stamp = now_ms()
    db.execute(
        "UPDATE context_rollover_checkpoints SET invalidated_ms=?,updated_ms=? WHERE id=? "
        "AND invalidated_ms IS NULL",
        (stamp, stamp, ident),
    )
