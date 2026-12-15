"""Authenticate local team mutations from Unix peer credentials and current runs."""

import ctypes
import hashlib
import hmac
import logging
import os
import re
import secrets
import socket
import struct
import sys
from time import monotonic

from uvicorn.protocols.http.h11_impl import H11Protocol

from roami_agent.dispatch.swarm_message_binding import bound_member
from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.serialization import encoded
from roami_agent.storage.approval_gate import audit_denial
from roami_agent.storage.database import row, rows
from roami_agent.storage.swarm_members import managed_team_task
from roami_agent.storage.swarm_repository import group
from roami_agent.tools.process import execute

MEMBER_CREDENTIAL_HEADER = "X-Roami-Member-Credential"
PEER_PID = "roami.unix_peer_pid"
CONNECTION_ID = "roami.unix_connection_id"
log = logging.getLogger(__name__)


def protect_signing_process():
    if sys.platform == "linux":
        # Keep the in-memory key and accepted sockets out of same-UID /proc and ptrace.
        if ctypes.CDLL(None, use_errno=True).prctl(4, 0, 0, 0, 0) != 0:  # PR_SET_DUMPABLE
            raise OSError(ctypes.get_errno(), "protect agent runtime")


def unix_peer_pid(peer):
    if peer is None or peer.family != socket.AF_UNIX:
        return None
    try:
        if hasattr(socket, "SO_PEERCRED"):
            pid, uid, _ = struct.unpack(
                "3i", peer.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, 12)
            )
            return pid if uid == os.geteuid() and pid > 0 else None
        if sys.platform == "darwin":
            pid = peer.getsockopt(0, 2)  # SOL_LOCAL, LOCAL_PEERPID
            return pid if pid > 0 else None
    except OSError:
        return None
    return None


class UnixPeerHTTP(H11Protocol):
    def connection_made(self, transport):
        super().connection_made(transport)
        peer = unix_peer_pid(transport.get_extra_info("socket"))
        connection = secrets.token_hex(16)
        app = self.app

        async def with_peer(scope, receive, send):
            if peer is not None:
                scope[PEER_PID] = peer
                scope[CONNECTION_ID] = connection
            await app(scope, receive, send)

        self.app = with_peer


class SwarmSocketAuth:
    def __init__(self, parent_pid=None):
        self.parent_pid = parent_pid
        self._signing_key = secrets.token_bytes(32)

    def is_host(self, request):
        return self.parent_pid is not None and request.scope.get(PEER_PID) == self.parent_pid

    def require_host(self, request):
        if not self.is_host(request):
            raise DomainError("SWARM_HOST_CREDENTIAL_REQUIRED", 403)

    def host_evidence(self, request):
        self.require_host(request)
        connection = request.scope.get(CONNECTION_ID)
        if not connection:
            raise DomainError("SWARM_HOST_CREDENTIAL_REQUIRED", 403)
        return f"unix-peer:{self.parent_pid}:{connection}"

    async def protect_team_resource(self, request, database):
        if request.method != "POST" or self.is_host(request):
            return
        parts = request.url.path.split("/")
        if (
            len(parts) == 7
            and parts[1:3] == ["v1", "swarms"]
            and parts[4] == "approvals"
            and parts[6] == "decision"
        ):
            log.warning("Denied approval decision from an untrusted peer")
            await database.call(lambda db: audit_denial(db, parts[3], parts[5]), write=True)
            self.require_host(request)
        if len(parts) == 6 and parts[1:3] == ["v1", "swarms"] and parts[4:] == ["recovery", "run"]:
            self.require_host(request)
            return
        if len(parts) != 5 or parts[1] != "v1":
            return
        resource, identifier, action = parts[2:]
        if resource == "conversations" and action in {"messages", "wake"}:
            statement = (
                "SELECT 1 FROM swarm_groups WHERE conversation_id=? "
                "UNION ALL SELECT 1 FROM swarm_member_instances WHERE conversation_id=?"
            )
            parameters = (identifier, identifier)
        elif resource == "tasks" and action in {
            "cancel",
            "steer",
            "verify",
            "reconcile",
            "close-session",
        }:
            if await database.call(lambda db: managed_team_task(db, identifier)):
                self.require_host(request)
            return
        elif resource == "resources" and action in {"pause", "resume"}:
            self.require_host(request)
            return
        else:
            return
        if await database.call(lambda db: row(db, statement, parameters)):
            self.require_host(request)

    @staticmethod
    def binding(body):
        return {"taskId": body.taskId, "runId": body.runId, "taskRevision": body.taskRevision}

    def _signature(self, connection, owner, sid, binding, expires):
        payload = encoded(["member", connection, owner, sid, binding, expires])
        return hmac.digest(self._signing_key, payload.encode(), hashlib.sha256).hex()

    def issue(self, request, owner, sid, binding):
        connection = request.scope.get(CONNECTION_ID)
        if not connection:
            raise DomainError("SWARM_MEMBER_CREDENTIAL_REQUIRED", 403)
        expires = int(monotonic()) + 30
        return f"{expires}.{self._signature(connection, owner, sid, binding, expires)}"

    def member_binding(self, request, owner, sid, body):
        connection = request.scope.get(CONNECTION_ID)
        values = request.headers.getlist(MEMBER_CREDENTIAL_HEADER)
        if (
            not connection
            or len(values) != 1
            or not re.fullmatch(r"[1-9][0-9]{0,15}\.[a-f0-9]{64}", values[0])
        ):
            raise DomainError("SWARM_MEMBER_CREDENTIAL_REQUIRED", 403)
        stamp, signature = values[0].split(".")
        expires = int(stamp)
        binding = self.binding(body)
        expected = self._signature(connection, owner, sid, binding, expires)
        if expires <= monotonic() or not hmac.compare_digest(signature, expected):
            raise DomainError("SWARM_MEMBER_CREDENTIAL_INVALID", 403)
        return binding

    async def credential(self, runtime, request, owner, sid, body):
        peer = request.scope.get(PEER_PID)
        if peer is None:
            raise DomainError("SWARM_MEMBER_CREDENTIAL_REQUIRED", 403)
        binding = self.binding(body)

        def current_launch(db):
            team = group(db, owner, sid)
            bound_member(db, team, binding, active_run=True)
            return row(db, "SELECT launch_id FROM task_attempts WHERE id=?", (body.runId,))[
                "launch_id"
            ]

        launch = await runtime.swarms.db.call(current_launch)
        settings = runtime.settings
        if settings is None:
            raise DomainError("SWARM_MEMBER_CREDENTIAL_REQUIRED", 403)
        try:
            result = await execute(
                [settings.cli_bin, "agent", "execution", "check-peer"],
                input_data=encoded({"pid": peer, "pane": body.pane, "launchKey": launch}).encode(),
                excluded_env=settings.provider_key_environments(),
                timeout=5,
                max_bytes=4096,
            )
        except (OSError, TimeoutError):
            raise DomainError("SWARM_MEMBER_CREDENTIAL_REQUIRED", 403) from None
        if result["exitCode"]:
            raise DomainError("SWARM_MEMBER_CREDENTIAL_REQUIRED", 403)
        if await runtime.swarms.db.call(current_launch) != launch:
            raise DomainError("TASK_RESULT_SUPERSEDED", 409)
        return self.issue(request, owner, sid, binding)

    async def discover_member_session(self, runtime, request, owner, body):
        """Resolve and attest an active managed member identity from Unix peer + pane."""
        peer = request.scope.get(PEER_PID)
        if peer is None:
            raise DomainError("SWARM_MEMBER_CREDENTIAL_REQUIRED", 403)
        settings = runtime.settings
        if settings is None:
            raise DomainError("SWARM_MEMBER_CREDENTIAL_REQUIRED", 403)

        def candidates(db):
            return rows(
                db,
                "SELECT g.id AS swarm_id,m.id AS member_id,m.name AS member_name,"
                "t.id AS task_id,t.revision AS task_revision,a.id AS run_id,a.launch_id "
                "FROM swarm_groups g "
                "JOIN swarm_members m ON m.swarm_id=g.id "
                "JOIN swarm_work_items w ON w.id=m.current_work_id AND w.swarm_id=g.id "
                "JOIN tasks t ON t.id=w.task_id "
                "JOIN task_attempts a ON a.task_id=t.id AND a.task_revision=t.revision "
                "WHERE g.owner_id=? AND g.archived=0 AND m.retired_ms IS NULL "
                "AND a.executor_kind='cli' AND a.finished_ms IS NULL AND a.launch_id IS NOT NULL "
                "AND t.state IN ('queued','preparing','running','verifying','waiting_user') "
                "AND a.attempt_no=(SELECT MAX(z.attempt_no) FROM task_attempts z WHERE z.task_id=t.id) "
                "AND NOT EXISTS(SELECT 1 FROM task_session_closures c WHERE c.task_id=t.id AND c.state IN ('closing','closed')) "
                "AND (? IS NULL OR g.id=?) "
                "AND (? IS NULL OR a.session_id=?) "
                "ORDER BY a.started_ms DESC, a.rowid DESC LIMIT 20",
                (owner, body.swarmId, body.swarmId, body.sessionId, body.sessionId),
            )

        matches = await runtime.swarms.db.call(candidates)
        for item in matches:
            try:
                result = await execute(
                    [settings.cli_bin, "agent", "execution", "check-peer"],
                    input_data=encoded(
                        {"pid": peer, "pane": body.pane, "launchKey": item["launch_id"]}
                    ).encode(),
                    excluded_env=settings.provider_key_environments(),
                    timeout=5,
                    max_bytes=4096,
                )
            except (OSError, TimeoutError):
                continue
            if result["exitCode"]:
                continue
            binding = {
                "taskId": item["task_id"],
                "runId": item["run_id"],
                "taskRevision": item["task_revision"],
            }

            def verify_current(db, item=item, binding=binding):
                team = group(db, owner, item["swarm_id"])
                bound_member(db, team, binding, active_run=True)
                launch = row(
                    db, "SELECT launch_id FROM task_attempts WHERE id=?", (item["run_id"],)
                )
                return launch["launch_id"] if launch else None

            if await runtime.swarms.db.call(verify_current) != item["launch_id"]:
                raise DomainError("TASK_RESULT_SUPERSEDED", 409)
            token = self.issue(request, owner, item["swarm_id"], binding)
            return {
                "swarmId": item["swarm_id"],
                "memberId": item["member_id"],
                "memberName": item["member_name"],
                "taskId": item["task_id"],
                "runId": item["run_id"],
                "taskRevision": item["task_revision"],
                "credential": token,
            }
        raise DomainError("SWARM_MEMBER_CREDENTIAL_REQUIRED", 403)
