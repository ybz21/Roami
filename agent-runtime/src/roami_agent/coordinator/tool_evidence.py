"""Read only the recorded evidence belonging to one admitted coordination batch."""

from roami_agent.storage.action_approval import ActionApprovalLedger
from roami_agent.storage.database import rows


class ToolEvidence:
    def __init__(self, db, batch):
        self._db, self._batch = db, batch

    def write_attempts(self, name):
        after = 0
        while page := rows(
            self._db,
            "SELECT x.rowid AS position,x.arguments_json,x.state,native_content(m.content_json) AS result "
            "FROM tool_calls x LEFT JOIN messages m ON m.id=x.result_message_id "
            "WHERE x.turn_id=? AND x.tool_name=? AND x.effect='write' AND x.rowid>? "
            "ORDER BY x.rowid LIMIT 32",
            (self._batch["turn_id"], name, after),
        ):
            yield from page
            after = page[-1]["position"]

    def action_version(self, ident):
        value = ActionApprovalLedger.version(self._db, self._batch["owner_id"], ident)
        if value and value["swarm_id"] == self._batch["swarm_id"]:
            return value
        return None

    def retained_artifact(self, artifact_id, kind):
        return ActionApprovalLedger.retained_artifact(
            self._db, self._batch["owner_id"], artifact_id, kind=kind
        )

    def receipts(self, tool_name, *, before_sequence=None, limit=32):
        return ActionApprovalLedger.tool_results(
            self._db,
            self._batch["owner_id"],
            self._batch["turn_id"],
            tool_name,
            before_sequence=before_sequence,
            limit=limit,
        )
