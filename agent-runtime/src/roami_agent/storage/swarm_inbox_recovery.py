"""Resolve an unanswered input already admitted by the original project Main."""

from roami_agent.storage.database import rows


def recoverable_replies(db, swarm_id, main_id, delegation_id, *, post_id=None):
    return {
        item["postId"]: item
        for item in rows(
            db,
            "SELECT i.post_id AS postId,r.author_member_id AS memberId,"
            "'coordination:'||b.id||':reply:'||i.post_id AS messageKey "
            "FROM swarm_inbox i JOIN swarm_post_routes r ON r.post_id=i.post_id "
            "JOIN swarm_posts p ON p.id=i.post_id AND p.swarm_id=r.swarm_id "
            "JOIN swarm_members m ON m.id=r.author_member_id AND m.swarm_id=r.swarm_id "
            "JOIN swarm_work_items w ON w.id=m.current_work_id AND w.swarm_id=m.swarm_id "
            "JOIN tasks t ON t.id=p.task_id AND t.id=w.task_id "
            "JOIN swarm_coordination_inputs x ON x.inbox_id=i.id "
            "JOIN swarm_coordination_batches b ON b.id=x.batch_id AND b.swarm_id=r.swarm_id "
            "JOIN turns previous ON previous.id=b.turn_id AND previous.conversation_id=i.main_conversation_id "
            "JOIN conversations c ON c.id=previous.conversation_id AND c.active_branch_id=previous.branch_id "
            "JOIN swarm_goal_delegations d ON d.id=b.delegation_id AND d.swarm_id=b.swarm_id "
            "LEFT JOIN swarm_post_routes response ON response.post_id=i.handled_post_id "
            "WHERE i.main_conversation_id=? AND r.swarm_id=? AND d.id=? AND d.revoked_ms IS NULL "
            "AND r.author_kind='member' AND m.retired_ms IS NULL "
            "AND r.author_member_id IN (SELECT value FROM json_each(d.member_ids_json)) "
            "AND previous.state IN ('completed','failed','cancelled','interrupted') AND previous.finished_ms IS NOT NULL "
            "AND c.deleted_ms IS NULL AND t.owner_id=c.owner_id AND t.origin_conversation_id=c.id "
            "AND r.source_task_revision=t.revision AND r.source_run_id=("
            "SELECT id FROM task_attempts WHERE task_id=t.id AND task_revision=t.revision "
            "ORDER BY attempt_no DESC LIMIT 1) "
            "AND (i.handled_post_id IS NULL OR (? IS NOT NULL AND response.swarm_id=r.swarm_id "
            "AND response.author_kind='main' AND response.reply_to_post_id=i.post_id "
            "AND response.message_key='coordination:'||b.id||':reply:'||i.post_id)) "
            "AND (? IS NULL OR i.post_id=?)",
            (main_id, swarm_id, delegation_id, post_id, post_id, post_id),
        )
    }
