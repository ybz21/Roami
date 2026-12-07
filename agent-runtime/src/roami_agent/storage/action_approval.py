"""Durable action intents, immutable versions and independent decisions."""

import hashlib
import json

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_delegations import visible_source
from roami_agent.storage.swarm_repository import receipt
from roami_agent.storage.tool_receipts import tool_receipts


class ActionApprovalLedger:
    @staticmethod
    def intent(db, owner, scope, action_kind, key, *, swarm):
        return row(
            db,
            "SELECT * FROM action_intents WHERE owner_id=? AND scope_kind=? AND scope_id=? "
            "AND action_kind=? AND business_key=? AND (scope_kind!='' OR swarm_id=?)",
            (owner, *scope, action_kind, key, swarm),
        )

    @staticmethod
    def record_intent(db, owner, scope, action_kind, key, *, swarm, delegation, member, turn):
        ident = identity()
        db.execute(
            "INSERT INTO action_intents(id,owner_id,scope_kind,scope_id,swarm_id,delegation_id,"
            "member_id,business_key,action_kind,created_turn_id,created_ms) VALUES(?,?,?,?,?,?,?,?,?,?,?)",
            (ident, owner, *scope, swarm, delegation, member, key, action_kind, turn, now_ms()),
        )
        return ident

    @staticmethod
    def owned_intent(db, owner, ident):
        return row(db, "SELECT * FROM action_intents WHERE owner_id=? AND id=?", (owner, ident))

    @staticmethod
    def version(db, owner, version):
        return row(
            db,
            "SELECT v.*,i.owner_id,i.scope_kind,i.scope_id,i.swarm_id,i.delegation_id,i.member_id,"
            "i.business_key,i.action_kind FROM action_versions v JOIN action_intents i ON i.id=v.item_id "
            "WHERE v.id=? AND i.owner_id=?",
            (version, owner),
        )

    @staticmethod
    def latest(db, intent):
        return row(
            db,
            "SELECT * FROM action_versions WHERE item_id=? ORDER BY sequence DESC LIMIT 1",
            (intent,),
        )

    @classmethod
    def record_version(
        cls, db, intent, *, author, revision, run, manifest, content_sha256, turn, account=None
    ):
        serial = encoded(manifest)
        digest = hashlib.sha256(serial.encode()).hexdigest()
        saved = row(
            db,
            "SELECT * FROM action_versions WHERE item_id=? AND manifest_sha256=?",
            (intent, digest),
        )
        if saved:
            return saved
        previous = cls.latest(db, intent)
        ident = identity()
        db.execute(
            "INSERT INTO action_versions VALUES(?,?,?,?,?,?,?,?,?,?,?,?)",
            (
                ident,
                intent,
                previous["sequence"] + 1 if previous else 1,
                author,
                revision,
                run,
                account,
                serial,
                digest,
                content_sha256,
                turn,
                now_ms(),
            ),
        )
        return row(db, "SELECT * FROM action_versions WHERE id=?", (ident,))

    @staticmethod
    def latest_decision(db, version):
        return row(
            db,
            "SELECT * FROM action_reviews WHERE version_id=? ORDER BY created_ms DESC,rowid DESC LIMIT 1",
            (version,),
        )

    @staticmethod
    def decision(db, version, turn):
        return row(
            db, "SELECT * FROM action_reviews WHERE version_id=? AND turn_id=?", (version, turn)
        )

    @classmethod
    def record_decision(cls, db, version, turn, assistant, lease, decision, proof, feedback):
        saved = cls.decision(db, version, turn)
        serial = encoded(proof)
        if saved:
            if (saved["decision"], saved["proof_json"], saved["feedback"]) != (
                decision,
                serial,
                feedback,
            ):
                raise DomainError("ACTION_REVIEW_CONFLICT", 409)
            return saved["id"]
        ident = identity()
        db.execute(
            "INSERT INTO action_reviews VALUES(?,?,?,?,?,?,?,?,?)",
            (ident, version, turn, assistant, lease, decision, serial, feedback, now_ms()),
        )
        return ident

    @staticmethod
    def command_record(db, owner, scope, key):
        return row(
            db,
            "SELECT digest,receipt_json FROM swarm_commands WHERE owner_id=? "
            "AND scope_kind=? AND scope_id=? AND command_key=?",
            (owner, *scope, key),
        )

    @classmethod
    def receipt(cls, db, owner, scope, key):
        saved = cls.command_record(db, owner, scope, key)
        return json.loads(saved["receipt_json"]) if saved else None

    @staticmethod
    def record_receipt(db, owner, key, payload, write, *, scope=None, swarm_id=None):
        return receipt(db, owner, key, payload, write, scope=scope, swarm_id=swarm_id)

    @staticmethod
    def approved_versions(db, owner, scope, swarm, delegation, *, limit=32, before=None):
        if type(limit) is not int or not 1 <= limit <= 64:
            raise DomainError("INVALID_ACTION_APPROVAL_LIMIT")
        return rows(
            db,
            "SELECT i.member_id,i.business_key,i.action_kind,v.account_identity,"
            "v.author_task_id,v.id AS version_id,r.id AS review_id,r.created_ms,"
            "r.rowid AS position,r.proof_json FROM action_intents i "
            "JOIN swarm_groups g ON g.id=i.swarm_id AND g.owner_id=i.owner_id "
            "JOIN swarm_goal_delegations d ON d.id=i.delegation_id AND d.swarm_id=g.id "
            "JOIN swarm_members m ON m.id=i.member_id AND m.swarm_id=g.id "
            "JOIN swarm_work_items w ON w.id=m.current_work_id AND w.swarm_id=g.id "
            "JOIN action_versions v ON v.item_id=i.id AND v.author_task_id=w.task_id "
            "JOIN tasks t ON t.id=v.author_task_id AND t.owner_id=i.owner_id "
            "AND t.origin_conversation_id=g.conversation_id "
            "JOIN action_reviews r ON r.id=(SELECT id FROM action_reviews WHERE version_id=v.id "
            "ORDER BY created_ms DESC,rowid DESC LIMIT 1) "
            "WHERE i.owner_id=? AND i.scope_kind=? AND i.scope_id=? AND g.id=? AND d.id=? "
            "AND d.revoked_ms IS NULL AND m.id IN (SELECT value FROM json_each(d.member_ids_json)) "
            "AND r.decision='approved' AND NOT EXISTS (SELECT 1 FROM action_versions newer "
            "WHERE newer.item_id=i.id AND newer.sequence>v.sequence) "
            "AND (? IS NULL OR (r.created_ms,r.rowid)<(?,?)) "
            "ORDER BY r.created_ms DESC,r.rowid DESC LIMIT ?",
            (
                owner,
                *scope,
                swarm,
                delegation,
                before[0] if before else None,
                *(before or (None, None)),
                limit,
            ),
        )

    @staticmethod
    def tool_results(
        db,
        owner,
        turn,
        name,
        *,
        conversation=None,
        before_message=None,
        before_sequence=None,
        idempotency_key=None,
        limit=32,
    ):
        """Page successful results in the owner's turn without interpreting their payloads."""
        return tool_receipts(
            db,
            owner,
            turn,
            name,
            conversation=conversation,
            before_message=before_message,
            before_sequence=before_sequence,
            idempotency_key=idempotency_key,
            limit=limit,
        )

    @staticmethod
    def retained_artifact(db, owner, artifact, *, digest=None, size=None, mime=None, kind=None):
        return row(
            db,
            "SELECT a.* FROM artifacts a WHERE a.id=? AND a.owner_id=? AND a.deleted_ms IS NULL "
            "AND a.purged_ms IS NULL AND (? IS NULL OR a.sha256=?) "
            "AND (? IS NULL OR a.size_bytes=?) AND (? IS NULL OR a.mime_type=?) "
            "AND (? IS NULL OR json_extract(a.metadata_json,'$.kind')=?) "
            "AND NOT EXISTS(SELECT 1 FROM memory_tombstones t WHERE t.owner_id=a.owner_id "
            "AND t.source_fingerprint=a.sha256)",
            (artifact, owner, digest, digest, size, size, mime, mime, kind, kind),
        )

    @staticmethod
    def review_visible(db, owner, conversation, review):
        message = row(
            db,
            "SELECT m.*,c.active_branch_id FROM messages m JOIN conversations c ON c.id=m.conversation_id "
            "WHERE m.id=? AND m.turn_id=? AND c.id=? AND c.owner_id=? AND c.deleted_ms IS NULL "
            "AND m.role='assistant' AND m.deleted_ms IS NULL AND m.status!='deleted' "
            "AND NOT EXISTS(SELECT 1 FROM context_omissions o JOIN messages source ON source.id=o.message_id "
            "WHERE o.owner_id=c.owner_id AND source.turn_id=m.turn_id)",
            (review["assistant_message_id"], review["turn_id"], conversation, owner),
        )
        return bool(message and visible_source(db, message["active_branch_id"], message))

    @staticmethod
    def linked_artifact(db, manifest_id, relative_path, digest, size):
        return row(
            db,
            "SELECT a.id,a.sha256 FROM artifact_source_files s JOIN artifacts a ON a.id=s.artifact_id WHERE "
            "s.manifest_artifact_id=? AND s.relative_path=? AND s.source_sha256=? AND s.source_size=?",
            (manifest_id, relative_path, digest, size),
        )

    @staticmethod
    def link_artifact(db, artifact_id, manifest_id, manifest_digest, relative_path, digest, size):
        return db.execute(
            "INSERT INTO "
            "artifact_source_files(artifact_id,manifest_artifact_id,manifest_sha256,relative_path,source_sha256,source_size) "
            "VALUES(?,?,?,?,?,?) ON CONFLICT(manifest_artifact_id,relative_path) DO NOTHING",
            (artifact_id, manifest_id, manifest_digest, relative_path, digest, size),
        )

    @staticmethod
    def run_deliverable(db, artifact_id, owner, task_id, digest, run_id):
        return row(
            db,
            "SELECT * FROM artifacts WHERE id=? AND owner_id=? AND task_id=? AND sha256=? AND deleted_ms IS "
            "NULL AND purged_ms IS NULL AND json_extract(metadata_json,'$.kind')='deliverable' AND "
            "json_extract(metadata_json,'$.runId')=? AND "
            "COALESCE(json_extract(metadata_json,'$.provisional'),0)=0 AND NOT EXISTS(SELECT 1 FROM "
            "memory_tombstones f WHERE f.owner_id=artifacts.owner_id AND "
            "f.source_fingerprint=artifacts.sha256)",
            (artifact_id, owner, task_id, digest, run_id),
        )

    @staticmethod
    def linked_source(db, artifact_id, digest, size):
        return row(
            db,
            "SELECT p.id,p.sha256 FROM artifact_source_files s JOIN artifacts p ON "
            "p.id=s.manifest_artifact_id WHERE s.artifact_id=? AND s.source_sha256=? AND s.source_size=? AND "
            "s.manifest_sha256=p.sha256",
            (artifact_id, digest, size),
        )

    @staticmethod
    def source_link(db, artifact_id):
        return row(
            db,
            "SELECT manifest_artifact_id,manifest_sha256 FROM artifact_source_files WHERE artifact_id=?",
            (artifact_id,),
        )

    @staticmethod
    def latest_main_manifest(db, turn_id):
        return row(
            db,
            "SELECT id,parts_json FROM prompt_manifests WHERE turn_id=? AND "
            "json_extract(parts_json,'$.role')='main' ORDER BY attempt_no DESC LIMIT 1",
            (turn_id,),
        )

    @staticmethod
    def active_review_turn(db, assistant_id, turn_id, conversation, owner, lease_epoch):
        return row(
            db,
            "SELECT t.*,c.owner_id FROM turns t JOIN conversations c ON c.id=t.conversation_id JOIN messages "
            "current ON current.id=? AND current.turn_id=t.id AND current.role='assistant' AND "
            "current.conversation_id=t.conversation_id AND current.branch_id=t.branch_id AND "
            "current.deleted_ms IS NULL AND current.status!='deleted' WHERE t.id=? AND t.conversation_id=? "
            "AND c.owner_id=? AND c.deleted_ms IS NULL AND t.state='running' AND "
            "t.branch_id=c.active_branch_id AND t.lease_epoch=?",
            (assistant_id, turn_id, conversation, owner, lease_epoch),
        )

    @staticmethod
    def capability_completion(db, event_key, turn_id, conversation):
        return row(
            db,
            "SELECT payload_json FROM events WHERE event_key=? AND turn_id=? AND conversation_id=? AND "
            "kind='capability.completed'",
            (event_key, turn_id, conversation),
        )
