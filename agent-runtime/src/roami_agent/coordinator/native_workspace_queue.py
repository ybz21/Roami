"""Resolve the latest coordinator workspace for the scheduler's directory guards."""

from roami_agent.storage.database import row, rows

CURRENT = (
    " FROM turns t JOIN conversations c ON c.id=t.conversation_id "
    "JOIN coordinator_providers p ON p.conversation_id=c.id AND p.owner_id=c.owner_id "
    "WHERE p.generation=(SELECT MAX(generation) FROM coordinator_providers WHERE conversation_id=c.id)"
)


def native_turn_binding(db, turn_id):
    value = row(db, "SELECT p.binding_json" + CURRENT + " AND t.id=?", (turn_id,))
    return value["binding_json"] if value else None


def running_native_mains(db):
    return rows(
        db,
        "SELECT t.id,t.conversation_id,p.binding_json AS native_binding_json"
        + CURRENT
        + " AND t.state='running'",
    )
