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
    return checkpoint_by_id(db, ident)


def checkpoint_by_id(db, ident):
    return row(db, "SELECT * FROM context_rollover_checkpoints WHERE id=?", (ident,))


def active_checkpoint(db, member_id):
    return row(
        db,
        "SELECT * FROM context_rollover_checkpoints WHERE member_id=? "
        "AND invalidated_ms IS NULL AND next_generation IS NULL",
        (member_id,),
    )


def record_compaction_failures(db, ident, failures, last_failed_job_id):
    db.execute(
        "UPDATE context_rollover_checkpoints SET failures=?,last_failed_job_id=?,updated_ms=? WHERE id=?",
        (failures, last_failed_job_id, now_ms(), ident),
    )


def record_compaction_snapshot(db, ident, summary_digest, snapshot_id, stamp):
    db.execute(
        "UPDATE context_rollover_checkpoints SET summary_digest=?,snapshot_id=?,updated_ms=? WHERE id=?",
        (summary_digest, snapshot_id, stamp, ident),
    )


def record_handoff(db, checkpoint, generation, evidence, turn_id, tail_sha256, text):
    ident = checkpoint["id"]
    db.execute(
        "UPDATE context_rollover_checkpoints SET next_generation=?,summary_digest=?,updated_ms=?,provider_source_json=? WHERE id=?",
        (
            generation,
            digest(checkpoint["source_sha256"], evidence, text),
            now_ms(),
            encoded(evidence),
            ident,
        ),
    )
    db.execute(
        "UPDATE swarm_member_provider_generations SET rollover_checkpoint_id=? WHERE member_id=? AND generation=?",
        (ident, checkpoint["member_id"], generation),
    )
    db.execute(
        "INSERT INTO context_rollover_handoffs VALUES(?,?,?,?,?)",
        (ident, evidence["launchKey"], turn_id, tail_sha256, text),
    )


def read_handoff(db, task, session_id):
    return row(
        db,
        "SELECT k.*,h.*,p.session_id,p.launch_key,EXISTS(SELECT 1 FROM task_attempts a "
        "WHERE a.session_id=p.session_id AND a.agent_conversation_id=p.provider_id) AS seeded FROM swarm_work_items w "
        "JOIN swarm_member_work b ON b.work_id=w.id "
        "JOIN swarm_member_provider_generations p ON p.member_id=b.member_id AND p.generation=w.execution_generation "
        "JOIN swarm_member_provider_generations origin ON origin.member_id=p.member_id AND origin.provider_id=p.provider_id "
        "AND origin.rollover_checkpoint_id IS NOT NULL "
        "LEFT JOIN context_rollover_checkpoints k ON k.id=origin.rollover_checkpoint_id "
        "LEFT JOIN context_rollover_handoffs h ON h.checkpoint_id=k.id "
        "WHERE w.task_id=? AND p.owner_id=? AND (? IS NULL OR p.session_id=?) "
        "ORDER BY origin.generation DESC LIMIT 1",
        (task["id"], task["owner_id"], session_id, session_id),
    )


def invalidate(db, ident):
    stamp = now_ms()
    db.execute(
        "UPDATE context_rollover_checkpoints SET invalidated_ms=?,updated_ms=? WHERE id=? "
        "AND invalidated_ms IS NULL",
        (stamp, stamp, ident),
    )
