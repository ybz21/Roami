"""Associate admitted scheduled turns with their durable background health stream."""

import json

from roami_agent.replies.background_health import background_outcome
from roami_agent.storage.database import row

NOTICE = "团队定时唤醒连续失败两次（{code}）。请检查会话、模型路由和最近一次运行记录。"


def scheduled_turn_outcome(db, turn, error):
    if turn.get("trigger_kind") != "continuation":
        return
    job = row(
        db,
        "SELECT json_extract(payload_json,'$.scheduleTrigger') AS slot FROM jobs "
        "WHERE kind='turn.run' AND aggregate_id=? AND state='running'",
        (turn["id"],),
    )
    if job and job["slot"]:
        slot = json.loads(job["slot"])
        background_outcome(
            db,
            turn["owner_id"],
            turn["conversation_id"],
            "scheduled_wakeup",
            slot["delegationId"],
            turn["id"],
            error,
            message=NOTICE,
        )


def scheduled_admission_failed(db, job_id, payload, error):
    team = row(
        db,
        "SELECT conversation_id FROM swarm_groups WHERE id=? AND owner_id=? AND archived=0",
        (payload["swarmId"], payload["ownerId"]),
    )
    if team:
        background_outcome(
            db,
            payload["ownerId"],
            team["conversation_id"],
            "scheduled_wakeup",
            payload["scheduleTrigger"]["delegationId"],
            job_id,
            error,
            message=NOTICE,
        )
