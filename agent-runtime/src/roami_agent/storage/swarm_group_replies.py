"""Mirror a completed Main answer into the group chat that requested it."""

from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_inbox import record_post
from roami_agent.storage.swarm_repository import changed


def sources(db, turn):
    if not turn.get("id") or not row(
        db, "SELECT 1 FROM sqlite_master WHERE type='index' AND name='swarm_posts_public_turn'"
    ):
        return []
    return rows(
        db,
        "SELECT p.id,p.swarm_id FROM swarm_posts p JOIN swarm_groups g ON g.id=p.swarm_id "
        "WHERE p.turn_id=? AND p.author='human' AND p.task_id IS NULL "
        "AND p.private_member_id IS NULL AND g.owner_id=? AND g.conversation_id=? ORDER BY p.id",
        (turn["id"], turn["owner_id"], turn["conversation_id"]),
    )


def bridge(db, turn, text):
    if not text.strip() or not row(
        db, "SELECT 1 FROM turns WHERE id=? AND state='completed'", (turn["id"],)
    ):
        return
    key = "main-group-reply:" + turn["id"]
    for source in sources(db, turn):
        team = row(db, "SELECT * FROM swarm_groups WHERE id=?", (source["swarm_id"],))
        if row(
            db,
            "SELECT 1 FROM swarm_posts p JOIN swarm_post_routes r ON r.post_id=p.id "
            "WHERE p.swarm_id=? AND p.author='main' AND p.private_member_id IS NULL "
            "AND r.author_kind='main' AND (r.message_key=? OR r.reply_to_post_id=? OR "
            "(r.recipient_member_id IS NULL AND r.reply_to_post_id IS NULL AND p.turn_id=?))",
            (team["id"], key, source["id"], turn["id"]),
        ):
            continue
        _, created = record_post(
            db,
            team,
            {"text": text, "kind": "reply", "replyTo": source["id"], "messageKey": key},
            "main",
            None,
            {"turnId": turn["id"]},
            key,
        )
        if created:
            changed(db, team, "swarm.message")
