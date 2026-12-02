"""Durable task session closure and the ancestry fence."""

from roami_agent.protocol.errors import DomainError
from roami_agent.storage.database import row


def session_closure(db, task_id):
    return row(db, "SELECT * FROM task_session_closures WHERE task_id=?", (task_id,))


def assert_session_open(db, task_id):
    closure = row(
        db,
        "WITH RECURSIVE parents(id,parent_task_id) AS (SELECT id,parent_task_id FROM tasks WHERE id=? UNION SELECT t.id,t.parent_task_id FROM tasks t JOIN parents p ON t.id=p.parent_task_id) SELECT c.* FROM task_session_closures c JOIN parents p ON p.id=c.task_id WHERE c.state!='failed' LIMIT 1",
        (task_id,),
    )
    if closure and closure["state"] != "failed":
        raise DomainError(
            "TASK_SESSION_CLOSED" if closure["state"] == "closed" else "TASK_SESSION_CLOSING", 409
        )
