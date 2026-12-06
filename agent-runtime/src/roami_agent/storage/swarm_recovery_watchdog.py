"""Redeliver orphaned evidence and surface team work that needs intervention."""

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import now_ms
from roami_agent.storage.database import event, row, rows
from roami_agent.storage.swarm_coordination import enqueue
from roami_agent.storage.swarm_state_machine import UNOBSERVED_DELIVERIES, result_recovery_teams

TASK_QUEUE_SLA_MS = 5 * 60 * 1000
WORK_SLA_MS = 60 * 60 * 1000
RESULT_SLA_MS = 15 * 60 * 1000


def _redeliver(db, owner, swarm_id):
    db.execute("SAVEPOINT recovery_enqueue")
    try:
        return enqueue(db, owner, swarm_id, result_redelivery=True)
    except DomainError:
        db.execute("ROLLBACK TO recovery_enqueue")
        return None
    finally:
        db.execute("RELEASE recovery_enqueue")


def _overdue(db, conversation_id, key, payload, **refs):
    key = "swarm.recovery.overdue:" + key
    if not row(db, "SELECT 1 FROM events WHERE event_key=?", (key,)):
        event(db, conversation_id, "swarm.recovery.overdue", payload, key=key, **refs)
        return payload
    return None


def scan(db):
    stamp = now_ms()
    alerts = []
    queued = db.execute(
        "UPDATE jobs SET state='queued',available_ms=? "
        "WHERE kind='swarm.coordinate' AND state='failed' AND lease_owner IS NULL",
        (stamp,),
    ).rowcount
    for team in result_recovery_teams(db):
        queued += bool(_redeliver(db, team["owner_id"], team["id"]))
    for delivery in rows(
        db,
        "SELECT r.receipt_id,b.id AS batch_id,b.swarm_id,b.delegation_id,t.id AS turn_id,t.conversation_id"
        + UNOBSERVED_DELIVERIES
        + "AND COALESCE(t.finished_ms,b.created_ms)<=? "
        "AND EXISTS(SELECT 1 FROM swarm_groups g JOIN conversations c ON c.id=g.conversation_id "
        "WHERE g.id=b.swarm_id AND g.archived=0 AND c.deleted_ms IS NULL)",
        (stamp - RESULT_SLA_MS,),
    ):
        alerts.append(
            _overdue(
                db,
                delivery["conversation_id"],
                f"result:{delivery['delegation_id']}:{delivery['receipt_id']}",
                {
                    "kind": "unobserved_result",
                    "swarmId": delivery["swarm_id"],
                    "batchId": delivery["batch_id"],
                    "receiptId": delivery["receipt_id"],
                },
                turn_id=delivery["turn_id"],
            )
        )
    for batch in rows(
        db,
        "SELECT b.id,b.swarm_id,t.id AS turn_id,t.conversation_id FROM swarm_coordination_batches b "
        "JOIN turns t ON t.id=b.turn_id JOIN conversations c ON c.id=t.conversation_id "
        "JOIN swarm_groups g ON g.id=b.swarm_id JOIN swarm_goal_delegations d ON d.id=b.delegation_id "
        "WHERE g.archived=0 AND c.deleted_ms IS NULL AND d.revoked_ms IS NULL "
        "AND t.state IN ('interrupted','failed','cancelled','completed') AND t.finished_ms<=? "
        "AND EXISTS(SELECT 1 FROM swarm_coordination_inputs x JOIN swarm_inbox i ON i.id=x.inbox_id "
        "WHERE x.batch_id=b.id AND i.handled_post_id IS NULL)",
        (stamp - RESULT_SLA_MS,),
    ):
        alerts.append(
            _overdue(
                db,
                batch["conversation_id"],
                f"inbox:{batch['id']}",
                {"kind": "unanswered_batch", "swarmId": batch["swarm_id"], "batchId": batch["id"]},
                turn_id=batch["turn_id"],
            )
        )
    for work in rows(
        db,
        "SELECT w.id,w.swarm_id,w.dispatch_error,w.dispatch_error_since_ms,g.conversation_id,"
        "t.id AS task_id,t.revision,t.state,t.updated_ms FROM swarm_work_items w "
        "JOIN swarm_groups g ON g.id=w.swarm_id "
        "JOIN conversations c ON c.id=g.conversation_id AND c.deleted_ms IS NULL "
        "LEFT JOIN tasks t ON t.id=w.task_id "
        "WHERE g.archived=0 AND ((w.dispatch_error IS NOT NULL AND w.dispatch_error_since_ms<=?) "
        "OR (t.state='waiting_user' AND t.updated_ms<=?))",
        (stamp - WORK_SLA_MS, stamp - WORK_SLA_MS),
    ):
        if (
            work["dispatch_error_since_ms"] is not None
            and work["dispatch_error_since_ms"] <= stamp - WORK_SLA_MS
            and work["dispatch_error"]
        ):
            alerts.append(
                _overdue(
                    db,
                    work["conversation_id"],
                    f"dispatch:{work['id']}:{work['dispatch_error_since_ms']}:{work['dispatch_error']}",
                    {
                        "kind": "dispatch_error",
                        "swarmId": work["swarm_id"],
                        "workId": work["id"],
                        "errorCode": work["dispatch_error"],
                    },
                )
            )
        if work["state"] == "waiting_user" and work["updated_ms"] <= stamp - WORK_SLA_MS:
            alerts.append(
                _overdue(
                    db,
                    work["conversation_id"],
                    f"verification:{work['task_id']}:{work['revision']}",
                    {
                        "kind": "waiting_user",
                        "swarmId": work["swarm_id"],
                        "taskId": work["task_id"],
                    },
                    task_id=work["task_id"],
                )
            )
    return queued, [alert for alert in alerts if alert]


def scan_task_queue(db, stamp, blockers, notify):
    alerts = []
    for job in rows(
        db,
        "SELECT j.id,j.aggregate_id AS task_id,MIN(j.available_ms,t.updated_ms) AS queued_ms,"
        "j.lease_owner,j.lease_until_ms,"
        "t.owner_id,t.origin_conversation_id,t.target_json,t.intent_json,"
        "a.executor_kind,a.native_branch_id FROM jobs j "
        "JOIN task_attempts a ON a.id=json_extract(j.payload_json,'$.runId') "
        "JOIN tasks t ON t.id=j.aggregate_id AND a.task_id=t.id AND a.task_revision=t.revision "
        "JOIN conversations c ON c.id=t.origin_conversation_id AND c.deleted_ms IS NULL "
        "WHERE j.kind='task.run' AND j.state='queued' AND j.attempts=0 AND t.state='queued' "
        "AND a.state='accepted' AND MIN(j.available_ms,t.updated_ms)<=? "
        "AND NOT EXISTS(SELECT 1 FROM events WHERE event_key='swarm.recovery.overdue:queue:'||j.id) "
        "ORDER BY queued_ms,j.rowid LIMIT 100",
        (stamp - TASK_QUEUE_SLA_MS,),
    ):
        payload = {
            "kind": "task_queue_starvation",
            "jobId": job["id"],
            "taskId": job["task_id"],
            "queuedMs": stamp - job["queued_ms"],
            **blockers(db, job),
        }
        cid = job["origin_conversation_id"]
        _overdue(db, cid, f"queue:{job['id']}", payload, task_id=job["task_id"])
        notify(db, job)
        alerts.append(payload)
    return alerts
