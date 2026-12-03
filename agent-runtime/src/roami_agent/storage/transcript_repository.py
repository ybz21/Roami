import json

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import event, row, rows


def owned(db, owner: str, conversation_id: str):
    result = row(
        db,
        "SELECT * FROM conversations WHERE id=? AND owner_id=? AND deleted_ms IS NULL",
        (conversation_id, owner),
    )
    if not result:
        raise DomainError("CONVERSATION_NOT_FOUND", 404)
    return result


def message(
    db,
    conversation_id,
    branch_id,
    role,
    content,
    *,
    turn_id=None,
    status="completed",
    message_id=None,
):
    seq = db.execute(
        "UPDATE branches SET head_seq=head_seq+1 WHERE id=? RETURNING head_seq", (branch_id,)
    ).fetchone()[0]
    ident = message_id or identity()
    db.execute(
        "INSERT INTO messages(id,conversation_id,branch_id,seq,turn_id,role,content_json,"
        "status,created_ms) VALUES(?,?,?,?,?,?,?,?,?)",
        (ident, conversation_id, branch_id, seq, turn_id, role, encoded(content), status, now_ms()),
    )
    db.execute("UPDATE conversations SET updated_ms=? WHERE id=?", (now_ms(), conversation_id))
    return ident


def history(db, branch_id, *, through=None, depth=0):
    if depth > 16:
        raise DomainError("BRANCH_DEPTH_EXCEEDED")
    branch = row(db, "SELECT * FROM branches WHERE id=?", (branch_id,))
    if not branch:
        raise DomainError("BRANCH_NOT_FOUND", 404)
    prefix = []
    if branch["parent_branch_id"]:
        cut = row(db, "SELECT seq FROM messages WHERE id=?", (branch["fork_message_id"],))
        prefix = history(db, branch["parent_branch_id"], through=cut["seq"], depth=depth + 1)
    suffix = rows(
        db,
        "SELECT * FROM messages WHERE branch_id=? AND seq<=? AND deleted_ms IS NULL "
        "AND status!='deleted' ORDER BY seq",
        (branch_id, branch["head_seq"] if through is None else through),
    )
    return prefix + suffix


def create_conversation(db, owner, title):
    cid, bid = identity(), identity()
    db.execute("INSERT OR IGNORE INTO owner_versions(owner_id) VALUES(?)", (owner,))
    db.execute(
        "INSERT INTO conversations(id,owner_id,title,created_ms,updated_ms) VALUES(?,?,?,?,?)",
        (cid, owner, title[:200], now_ms(), now_ms()),
    )
    db.execute(
        "INSERT INTO branches(id,conversation_id,created_ms) VALUES(?,?,?)",
        (bid, cid, now_ms()),
    )
    db.execute("UPDATE conversations SET active_branch_id=? WHERE id=?", (bid, cid))
    db.execute(
        "INSERT INTO channel_bindings(id,conversation_id,channel_kind,route_json,created_ms) VALUES(?,?,'im',?,?)",
        ("agent.app:" + cid, cid, encoded({"kind": "app"}), now_ms()),
    )
    event(db, cid, "conversation.created", {"conversationId": cid, "branchId": bid})
    return owned(db, owner, cid)


def pending_question(db, branch_id):
    """True while the newest spoken turn in this branch is an unanswered question."""
    seen = set()
    while branch_id and branch_id not in seen:
        seen.add(branch_id)
        message = row(
            db,
            "SELECT role,content_json FROM messages WHERE branch_id=? AND deleted_ms IS NULL "
            "AND status NOT IN ('deleted','failed') AND role IN ('user','assistant') "
            "ORDER BY seq DESC LIMIT 1",
            (branch_id,),
        )
        if message:
            return message["role"] == "assistant" and bool(
                json.loads(message["content_json"]).get("question")
            )
        parent = row(db, "SELECT parent_branch_id FROM branches WHERE id=?", (branch_id,))
        branch_id = parent["parent_branch_id"] if parent else None
    return False


def assert_main_idle(db, conversation, *, ignore_turn_id=None, allow_queued=False):
    branch = conversation["active_branch_id"]
    if row(
        db,
        "SELECT id FROM turns WHERE branch_id=? AND (state='running' OR (NOT ? AND state='queued')) "
        "AND (? IS NULL OR id!=?) LIMIT 1",
        (branch, allow_queued, ignore_turn_id, ignore_turn_id),
    ):
        raise DomainError("MAIN_BUSY", 409)
    if pending_question(db, branch):
        raise DomainError("MAIN_WAITING_USER", 409)
