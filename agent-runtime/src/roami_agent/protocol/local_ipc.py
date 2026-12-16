"""Cross-platform local IPC, file locking, and private file helpers for Roami Agent."""

from __future__ import annotations

import hmac
import json
import os
import secrets
import stat
import sys
import threading
from pathlib import Path

import httpx

if os.name != "nt":
    import fcntl
else:  # pragma: no cover - Windows only
    import msvcrt

LOCAL_TOKEN_HEADER = "X-Roami-Local-Token"
PEER_PID = "roami.unix_peer_pid"
CONNECTION_ID = "roami.unix_connection_id"


def is_windows() -> bool:
    return os.name == "nt"


def current_uid_tag() -> str:
    if is_windows():
        raw = os.environ.get("USERNAME", "user")
        return "".join(ch for ch in raw if ch.isalnum() or ch in ("-", "_")) or "user"
    return str(os.getuid())


def owned_by_current_user(info: os.stat_result, *, effective: bool = False) -> bool:
    if is_windows():
        return True
    uid = os.geteuid() if effective else os.getuid()
    return info.st_uid == uid


def is_private_dir(info: os.stat_result, *, effective: bool = False) -> bool:
    if not stat.S_ISDIR(info.st_mode):
        return False
    if is_windows():
        return True
    return owned_by_current_user(info, effective=effective) and (info.st_mode & 0o077) == 0


def is_private_file(info: os.stat_result, *, effective: bool = False) -> bool:
    if not stat.S_ISREG(info.st_mode):
        return False
    if is_windows():
        return True
    return owned_by_current_user(info, effective=effective) and (info.st_mode & 0o077) == 0


def chmod_private_fd(fd: int, mode: int = 0o600) -> None:
    if not is_windows() and hasattr(os, "fchmod"):
        os.fchmod(fd, mode)


def lock_file(fd: int, *, exclusive: bool = True, nonblocking: bool = True) -> None:
    if not is_windows():
        flags = fcntl.LOCK_EX if exclusive else fcntl.LOCK_SH
        if nonblocking:
            flags |= fcntl.LOCK_NB
        fcntl.flock(fd, flags)
        return
    # Windows advisory range lock on byte 0 (non-exclusive shared locks degrade cleanly).
    if not exclusive:
        return
    os.lseek(fd, 0, os.SEEK_SET)
    mode = msvcrt.LK_NBLCK if nonblocking else msvcrt.LK_LOCK
    try:
        msvcrt.locking(fd, mode, 1)
    except OSError as exc:
        raise BlockingIOError("file is already locked") from exc


def read_local_endpoint(path: str | Path) -> tuple[str, int, str]:
    data = json.loads(Path(path).read_text(encoding="utf-8"))
    host = data["host"]
    port = int(data["port"])
    token = str(data["token"])
    if host != "127.0.0.1" or not (1 <= port <= 65535) or len(token) < 32:
        raise ValueError("AGENT_ENDPOINT_INVALID")
    return host, port, token


def write_local_endpoint(path: str | Path, port: int, token: str) -> None:
    target = Path(path)
    target.parent.mkdir(parents=True, exist_ok=True)
    tmp = target.with_name(f".{target.name}.{secrets.token_hex(4)}.tmp")
    payload = json.dumps({"host": "127.0.0.1", "port": port, "token": token})
    tmp.write_text(payload, encoding="utf-8")
    os.replace(tmp, target)


class LocalEndpointTransport(httpx.AsyncBaseTransport):
    """Connects via Unix domain socket on POSIX and token-authenticated loopback TCP on Windows."""

    def __init__(self, socket_path: str | Path):
        self.socket_path = str(socket_path)
        if not is_windows():
            self._transport = httpx.AsyncHTTPTransport(uds=self.socket_path, retries=0)
        else:
            self._transport = httpx.AsyncHTTPTransport(retries=0)

    async def handle_async_request(self, request: httpx.Request) -> httpx.Response:
        if not is_windows():
            return await self._transport.handle_async_request(request)
        try:
            host, port, token = read_local_endpoint(self.socket_path)
        except (OSError, ValueError, KeyError, TypeError) as exc:
            raise httpx.ConnectError(f"local endpoint unavailable: {exc}") from exc
        headers = request.headers.copy()
        headers[LOCAL_TOKEN_HEADER] = token
        forwarded = httpx.Request(
            request.method,
            request.url.copy_with(scheme="http", host=host, port=port),
            headers=headers,
            stream=request.stream,
            extensions=request.extensions,
        )
        return await self._transport.handle_async_request(forwarded)

    async def aclose(self) -> None:
        await self._transport.aclose()


def protect_asgi_local_token(app, token: str, *, parent_pid: int | None = None):
    """ASGI wrapper enforcing X-Roami-Local-Token on Windows loopback TCP endpoints."""

    expected = token.encode("ascii")
    header_name = LOCAL_TOKEN_HEADER.lower().encode("ascii")

    async def wrapped(scope, receive, send):
        if scope.get("type") in {"http", "websocket"}:
            provided = b""
            for key, value in scope.get("headers") or ():
                if key.lower() == header_name:
                    provided = value
                    break
            if not provided or not hmac.compare_digest(provided, expected):
                if scope["type"] == "http":
                    await send(
                        {
                            "type": "http.response.start",
                            "status": 403,
                            "headers": [(b"content-type", b"text/plain")],
                        }
                    )
                    await send({"type": "http.response.body", "body": b"forbidden"})
                    return
                await send({"type": "websocket.close", "code": 4403})
                return
            if parent_pid is not None:
                scope[PEER_PID] = parent_pid
                scope[CONNECTION_ID] = secrets.token_hex(16)
        await app(scope, receive, send)

    return wrapped


def watch_parent_stdin(server) -> None:
    """Exit server cleanly when the parent-owned stdin pipe closes on Windows."""

    def _watch():
        try:
            while True:
                chunk = sys.stdin.buffer.read(1)
                if not chunk:
                    break
        except OSError:
            pass
        server.should_exit = True

    threading.Thread(target=_watch, name="parent-stdin-watch", daemon=True).start()
