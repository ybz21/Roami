#!/usr/bin/env python3
"""Minimal external exec plugin demonstrating Phase 1 decoupled UI + Bridge RPC.

Uses Roami's LSP Content-Length framed JSON-RPC 2.0 protocol over stdio
(initialize, plugin/invokeCommand, plugin/onEvent, plugin/deactivate).
"""
import json
import sys
import time


def read_msg(stdin):
    length = 0
    while True:
        line = stdin.readline()
        if not line:
            return None
        line = line.strip()
        if not line:
            if length:
                break
            continue
        if line.lower().startswith(b"content-length:"):
            length = int(line.split(b":", 1)[1])
    body = stdin.read(length)
    return json.loads(body)


def send(obj):
    body = json.dumps(obj, ensure_ascii=False).encode("utf-8")
    sys.stdout.buffer.write(b"Content-Length: %d\r\n\r\n" % len(body))
    sys.stdout.buffer.write(body)
    sys.stdout.buffer.flush()


def reply(mid, result=None, error=None):
    msg = {"jsonrpc": "2.0", "id": mid}
    if error is not None:
        msg["error"] = error
    else:
        msg["result"] = result
    send(msg)


def main():
    stdin = sys.stdin.buffer
    ctx = {}
    while True:
        msg = read_msg(stdin)
        if msg is None:
            return
        mid, method = msg.get("id"), msg.get("method")
        params = msg.get("params") or {}
        if method == "initialize":
            ctx.update(params)
            reply(mid, {"commands": ["ping"]})
        elif method == "plugin/invokeCommand":
            if params.get("command") == "ping":
                reply(mid, {"ok": True, "message": "pong", "ts": int(time.time())})
            else:
                reply(mid, error={"code": -32601, "message": "unknown command"})
        elif method == "plugin/onEvent":
            reply(mid, {"handled": False})
        elif method == "plugin/deactivate":
            reply(mid, {"ok": True})
            return
        elif mid is not None:
            reply(mid, error={"code": -32601, "message": f"unknown method: {method}"})


if __name__ == "__main__":
    main()
