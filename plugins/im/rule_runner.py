"""Isolated Python rule-script sandbox for Roami IM -> Home Personal Agent.

Runs with strict CPU/RAM/file limits and a minimal builtin allowlist.
Scripts cannot import I/O/network modules or send messages directly; they only
declare structured trigger/digest plans via ctx.trigger() / ctx.digest().
"""

import ast
import contextlib
import io
import json
import resource
import sys
from types import SimpleNamespace

FORBIDDEN_IMPORTS = {
    "os",
    "sys",
    "subprocess",
    "socket",
    "urllib",
    "http",
    "requests",
    "shutil",
    "pathlib",
    "importlib",
    "ctypes",
    "multiprocessing",
    "threading",
    "signal",
    "builtins",
}

FORBIDDEN_CALLS = {
    "__import__",
    "eval",
    "exec",
    "compile",
    "open",
    "getattr",
    "setattr",
    "delattr",
    "globals",
    "locals",
    "vars",
    "input",
    "breakpoint",
}

SAFE_BUILTINS = {
    "abs": abs,
    "all": all,
    "any": any,
    "bool": bool,
    "dict": dict,
    "enumerate": enumerate,
    "float": float,
    "int": int,
    "isinstance": isinstance,
    "len": len,
    "list": list,
    "max": max,
    "min": min,
    "print": print,
    "range": range,
    "round": round,
    "set": set,
    "sorted": sorted,
    "str": str,
    "sum": sum,
    "tuple": tuple,
    "zip": zip,
}


def check_ast(code: str) -> None:
    tree = ast.parse(code, filename="<rules.py>", mode="exec")
    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            for alias in node.names:
                root = alias.name.split(".")[0]
                if root in FORBIDDEN_IMPORTS:
                    raise ValueError(f"forbidden import: {alias.name}")
        elif isinstance(node, ast.ImportFrom):
            root = (node.module or "").split(".")[0]
            if root in FORBIDDEN_IMPORTS:
                raise ValueError(f"forbidden import: {node.module}")
        elif isinstance(node, ast.Call) and isinstance(node.func, ast.Name):
            if node.func.id in FORBIDDEN_CALLS:
                raise ValueError(f"forbidden call: {node.func.id}")
        elif isinstance(node, ast.Attribute) and node.attr.startswith("__"):
            raise ValueError(f"forbidden dunder attribute: {node.attr}")


def main() -> None:
    resource.setrlimit(resource.RLIMIT_CPU, (2, 3))
    resource.setrlimit(resource.RLIMIT_AS, (256 * 1024 * 1024, 256 * 1024 * 1024))
    resource.setrlimit(resource.RLIMIT_FSIZE, (512 * 1024, 512 * 1024))

    req = json.load(sys.stdin)
    code = req.get("code", "")
    events = req.get("events") or []
    config = req.get("config") or {}
    logs = io.StringIO()

    try:
        check_ast(code)
        namespace = {"__builtins__": SAFE_BUILTINS, "__name__": "roami_im_rules"}
        with contextlib.redirect_stdout(logs), contextlib.redirect_stderr(logs):
            exec(compile(code, "<rules.py>", "exec"), namespace)
            callback = namespace.get("on_message")
            if not callable(callback):
                raise ValueError("rules.py must define callable on_message(event, ctx)")

            results = []
            for ev in events:
                plans = []

                class Context:
                    def __init__(self, cfg, now_ms):
                        self.config = cfg
                        self.now_ms = now_ms

                    def trigger(
                        self,
                        *,
                        rule_id,
                        action="notify",
                        priority="normal",
                        delay_seconds=0,
                        condition=None,
                        hint="",
                    ):
                        if len(plans) >= 20:
                            raise ValueError("at most 20 plans per event")
                        plans.append(
                            {
                                "kind": "trigger",
                                "rule_id": str(rule_id),
                                "action": str(action),
                                "priority": str(priority),
                                "delay_seconds": int(delay_seconds or 0),
                                "condition": condition,
                                "hint": str(hint or ""),
                            }
                        )

                    def digest(self, *, rule_id, bucket="daily_1800", schedule="18:00", hint=""):
                        if len(plans) >= 20:
                            raise ValueError("at most 20 plans per event")
                        plans.append(
                            {
                                "kind": "digest",
                                "rule_id": str(rule_id),
                                "action": "notify",
                                "bucket": str(bucket),
                                "schedule": str(schedule),
                                "hint": str(hint or ""),
                            }
                        )

                    @staticmethod
                    def require_unread(
                        source="platform_self",
                        max_age_seconds=15,
                        unknown="wait",
                        max_wait_seconds=300,
                    ):
                        return {
                            "source": str(source),
                            "max_age_seconds": int(max_age_seconds),
                            "unknown": str(unknown),
                            "max_wait_seconds": int(max_wait_seconds),
                        }

                ev_obj = SimpleNamespace(**ev)
                callback(ev_obj, Context(config, ev.get("created_at_ms", 0)))
                results.append({"message_id": ev.get("message_id", ""), "plans": plans})

        print(
            json.dumps(
                {"ok": True, "results": results, "logs": logs.getvalue()[-2000:]},
                ensure_ascii=False,
            )
        )
    except Exception as exc:
        print(
            json.dumps(
                {
                    "ok": False,
                    "error": f"{type(exc).__name__}: {str(exc)[:1000]}",
                    "logs": logs.getvalue()[-2000:],
                },
                ensure_ascii=False,
            )
        )


if __name__ == "__main__":
    main()
