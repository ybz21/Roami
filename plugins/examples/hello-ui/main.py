#!/usr/bin/env python3
"""Minimal external plugin demonstrating Phase 1 decoupled UI + Bridge RPC."""
import json
import sys
import time


def main():
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        req = json.loads(line)
        req_id = req.get("id")
        method = req.get("method")
        if method == "initialize":
            resp = {"jsonrpc": "2.0", "id": req_id, "result": {"ok": True}}
        elif method == "command":
            params = req.get("params") or {}
            if params.get("name") == "ping":
                resp = {
                    "jsonrpc": "2.0",
                    "id": req_id,
                    "result": {"ok": True, "message": "pong", "ts": int(time.time())},
                }
            else:
                resp = {"jsonrpc": "2.0", "id": req_id, "error": {"code": -32601, "message": "unknown command"}}
        else:
            resp = {"jsonrpc": "2.0", "id": req_id, "result": None}
        sys.stdout.write(json.dumps(resp) + "\n")
        sys.stdout.flush()


if __name__ == "__main__":
    main()
