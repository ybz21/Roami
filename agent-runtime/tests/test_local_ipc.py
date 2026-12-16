"""Unit tests for cross-platform local IPC endpoint and token authentication."""

import asyncio
import secrets

import pytest

from roami_agent.protocol.local_ipc import (
    CONNECTION_ID,
    LOCAL_TOKEN_HEADER,
    PEER_PID,
    lock_file,
    protect_asgi_local_token,
    read_local_endpoint,
    write_local_endpoint,
)


def test_local_endpoint_roundtrip(tmp_path):
    endpoint = tmp_path / "agent-test.sock"
    token = secrets.token_hex(32)
    write_local_endpoint(endpoint, 43210, token)
    host, port, got_token = read_local_endpoint(endpoint)
    assert host == "127.0.0.1"
    assert port == 43210
    assert got_token == token


def test_local_endpoint_rejects_non_loopback(tmp_path):
    endpoint = tmp_path / "bad.sock"
    endpoint.write_text('{"host":"0.0.0.0","port":1234,"token":"' + "a" * 64 + '"}')
    with pytest.raises(ValueError, match="AGENT_ENDPOINT_INVALID"):
        read_local_endpoint(endpoint)


def test_asgi_token_middleware_enforces_token_and_injects_peer():
    seen = {}

    async def inner(scope, receive, send):
        seen["peer"] = scope.get(PEER_PID)
        seen["conn"] = scope.get(CONNECTION_ID)
        await send({"type": "http.response.start", "status": 200, "headers": []})
        await send({"type": "http.response.body", "body": b"ok"})

    token = secrets.token_hex(32)
    app = protect_asgi_local_token(inner, token, parent_pid=9999)

    async def call(headers):
        sent = []

        async def receive():
            return {"type": "http.request", "body": b""}

        async def send(msg):
            sent.append(msg)

        await app({"type": "http", "headers": headers}, receive, send)
        return sent

    denied = asyncio.run(call([]))
    assert denied[0]["status"] == 403
    assert seen == {}

    wrong = asyncio.run(call([(LOCAL_TOKEN_HEADER.lower().encode(), b"wrong")]))
    assert wrong[0]["status"] == 403

    allowed = asyncio.run(call([(LOCAL_TOKEN_HEADER.lower().encode(), token.encode())]))
    assert allowed[0]["status"] == 200
    assert seen["peer"] == 9999
    assert isinstance(seen["conn"], str) and len(seen["conn"]) == 32


def test_lock_file_nonblocking(tmp_path):
    path = tmp_path / "test.lock"
    with path.open("w+b") as first, path.open("r+b") as second:
        lock_file(first.fileno(), exclusive=True, nonblocking=True)
        with pytest.raises((BlockingIOError, OSError)):
            lock_file(second.fileno(), exclusive=True, nonblocking=True)
