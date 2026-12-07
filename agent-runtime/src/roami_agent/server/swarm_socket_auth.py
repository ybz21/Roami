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
from roami_agent.storage.database import row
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
