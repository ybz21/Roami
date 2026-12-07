"""Scheduler leases, independent of the native execution writer fence."""

import hashlib

from roami_agent.storage.database import row, rows

LEASE_MS = 30_000
PREPARING = ""
WAIT_REASON = "SWARM_WORKSPACE_RESERVED"


def directory_digest(directory):
    return hashlib.sha256("\0".join(directory).encode()).hexdigest() if directory else PREPARING


def claim(db, digest, kind, holder, conversation, fence, stamp, *, lease_ms=LEASE_MS):
    db.execute("DELETE FROM workspace_reservations WHERE lease_until_ms<=?", (stamp,))
    return (
        db.execute(
            "INSERT INTO workspace_reservations "
            "SELECT ?,?,?,?,?,? WHERE NOT EXISTS(SELECT 1 FROM workspace_reservations "
            "WHERE directory_digest IN (?,?) OR ?=?)",
            (
                digest,
                kind,
                holder,
                conversation,
                stamp + lease_ms,
                fence,
                digest,
                PREPARING,
                digest,
                PREPARING,
            ),
        ).rowcount
        == 1
    )


def resolve(db, fence, digest, stamp):
    return (
        db.execute(
            "UPDATE workspace_reservations SET directory_digest=? WHERE fence_token=? "
            "AND directory_digest=? AND lease_until_ms>? AND NOT EXISTS("
            "SELECT 1 FROM workspace_reservations WHERE directory_digest=?)",
            (digest, fence, PREPARING, stamp, digest),
        ).rowcount
        == 1
    )


def renew(db, fence, stamp):
    return (
        db.execute(
            "UPDATE workspace_reservations SET lease_until_ms=? WHERE fence_token=? AND lease_until_ms>?",
            (stamp + LEASE_MS, fence, stamp),
        ).rowcount
        == 1
    )


def release(db, fence):
    return (
        db.execute("DELETE FROM workspace_reservations WHERE fence_token=?", (fence,)).rowcount == 1
    )


def read(db, stamp):
    return rows(db, "SELECT * FROM workspace_reservations WHERE lease_until_ms>?", (stamp,))


def held(db, fence, stamp):
    return bool(
        row(
            db,
            "SELECT 1 FROM workspace_reservations WHERE fence_token=? AND lease_until_ms>?",
            (fence, stamp),
        )
    )
