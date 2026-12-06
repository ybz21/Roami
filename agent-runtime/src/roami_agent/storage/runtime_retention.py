"""Archive settled, unreferenced history while preserving the active ledgers."""

from roami_agent.protocol.identity import now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.external_action_reconciliation import RETENTION_CANDIDATES

RETENTION_MS = 30 * 24 * 60 * 60 * 1000
BATCH_SIZE = 128

CANDIDATES = {
    "tool_call_reconciliations": RETENTION_CANDIDATES,
    "events": (
        "SELECT e.* FROM events e LEFT JOIN turns t ON t.id=e.turn_id "
        "WHERE e.kind IN ('message.delta','swarm.changed','swarm.inbox.read') AND e.created_ms<? "
        "AND (e.kind!='message.delta' OR t.state IN ('completed','failed','interrupted')) "
        "AND NOT EXISTS(SELECT 1 FROM tasks WHERE id=e.task_id "
        "AND state NOT IN ('succeeded','failed','cancelled')) "
        "AND e.id < (SELECT MAX(last.id) FROM events last WHERE last.conversation_id=e.conversation_id) "
        "AND NOT EXISTS(SELECT 1 FROM deliveries WHERE event_id=e.id) "
        "AND NOT EXISTS(SELECT 1 FROM reminder_firings WHERE event_id=e.id) "
        "AND NOT EXISTS(SELECT 1 FROM notification_send_windows WHERE event_id=e.id) "
        "AND NOT EXISTS(SELECT 1 FROM memory_sources WHERE event_id=e.id) "
        "AND NOT EXISTS(SELECT 1 FROM swarm_coordination_results WHERE receipt_id=e.id) "
        "AND NOT EXISTS(SELECT 1 FROM swarm_result_observations WHERE receipt_id=e.id) "
        "ORDER BY e.id LIMIT ?"
    ),
    "jobs": (
        "SELECT * FROM jobs WHERE state='done' AND lease_owner IS NULL AND lease_until_ms IS NULL "
        "AND kind='swarm.advance' AND available_ms<? ORDER BY available_ms LIMIT ?"
    ),
    "swarm_posts": (
        "SELECT p.* FROM swarm_posts p WHERE p.created_ms<? "
        "AND p.id < (SELECT newer.id FROM swarm_posts newer WHERE newer.swarm_id=p.swarm_id "
        "ORDER BY newer.id DESC LIMIT 1 OFFSET 99) "
        "AND (p.turn_id IS NULL OR EXISTS(SELECT 1 FROM turns WHERE id=p.turn_id "
        "AND state IN ('completed','failed','interrupted'))) "
        "AND (p.author!='human' OR p.turn_id IS NOT NULL OR p.delivery_json IS NOT NULL) "
        "AND NOT EXISTS(SELECT 1 FROM tasks WHERE id=p.task_id "
        "AND state NOT IN ('succeeded','failed','cancelled')) "
        "AND NOT EXISTS(SELECT 1 FROM swarm_post_routes WHERE post_id=p.id OR reply_to_post_id=p.id) "
        "AND NOT EXISTS(SELECT 1 FROM swarm_inbox WHERE handled_post_id=p.id) "
        "AND NOT EXISTS(SELECT 1 FROM swarm_commands WHERE json_extract(CASE WHEN json_valid(receipt_json) THEN receipt_json ELSE '{}' END,'$.id')=p.id) "
        "ORDER BY p.created_ms LIMIT ?"
    ),
}


async def collect_runtime_history(database, *, stamp=None):
    stamp = now_ms() if stamp is None else stamp
    bounds = stamp - RETENTION_MS, BATCH_SIZE

    def candidates(db):
        return [source for source, sql in CANDIDATES.items() if db.execute(sql, bounds).fetchone()]

    def archive(db, sources):
        count = 0
        for source in sources:
            records = db.execute(CANDIDATES[source], bounds).fetchall()
            db.executemany(
                "INSERT INTO runtime_history(source,source_id,archived_ms,record_json) VALUES(?,?,?,?)",
                [(source, str(record["id"]), stamp, encoded(dict(record))) for record in records],
            )
            db.executemany(
                f"DELETE FROM {source} WHERE id=?", [(record["id"],) for record in records]
            )
            count += len(records)
        return count

    sources = await database.call(candidates)
    return await database.call(lambda db: archive(db, sources), write=True) if sources else 0
