"""Bounded execution previews with the same redaction for SSE and detail reads."""

import json
import re
import shlex

SENSITIVE = re.compile(
    r"^(api[-_]?key|authorization|password|passwd|secret|access[-_]?token|refresh[-_]?token|cookie|set-cookie|.*base64)$",
    re.IGNORECASE,
)
# Plain-text previews lose the dict keys that used to mark a secret, so catch the
# command-line flag and KEY=value forms too.
SENSITIVE_PAIR = re.compile(
    r"(?i)((?:-{1,2}[A-Za-z0-9_-]*(?:password|passwd|secret|token|api[-_]?key|authorization)"
    r"[ \t=]|\b(?:password|passwd|secret|api[-_]?key|authorization)\b[ \t]*[=:][ \t]*))"
    r"(\S+)"
)

COMMAND_TOOLS = frozenset({"bash", "shell"})
PATH_TOOLS = frozenset({"read", "file_read", "edit", "file_patch", "write", "file_write"})
ENTRY_FIELDS = ("commands", "items", "suggestions")
SUMMARY_LENGTH = 160


def redact_text(value):
    value = re.sub(r"sk-[A-Za-z0-9_-]{12,}", "[redacted]", value)
    value = re.sub(r"(?i)Bearer\s+[A-Za-z0-9._~+/-]+=*", "Bearer [redacted]", value)
    value = SENSITIVE_PAIR.sub(r"\1[redacted]", value)
    return re.sub(r"data:image/[^;\s]+;base64,[A-Za-z0-9+/=]+", "[image data omitted]", value)


def preview(value, *, limit=16000):
    def redact(item, depth=0):
        if depth > 12:
            return "[nested content omitted]"
        if isinstance(item, dict):
            return {
                key: "[redacted]" if SENSITIVE.match(key) else redact(value, depth + 1)
                for key, value in item.items()
            }
        if isinstance(item, list):
            return [redact(value, depth + 1) for value in item]
        if isinstance(item, str):
            return redact_text(item)
        return item

    text = json.dumps(redact(value), ensure_ascii=False, indent=2)
    return {"text": text[:limit], "truncated": len(text) > limit}


def _bounded(text, limit):
    return {"text": text[:limit], "truncated": len(text) > limit}


def _line(value):
    return " ".join(str(value).split())


def _command(arguments):
    command = arguments.get("command")
    if isinstance(command, str) and command.strip():
        return command
    argv = arguments.get("argv")
    if isinstance(argv, list) and argv and all(isinstance(item, str) for item in argv):
        return shlex.join(argv)
    return None


def plain_input(name, arguments):
    """What the call asked for, in the shape a reader already knows."""
    if not isinstance(arguments, dict):
        return None
    if name in COMMAND_TOOLS:
        return _command(arguments)
    if name in PATH_TOOLS:
        path = arguments.get("path")
        if not isinstance(path, str) or not path.strip():
            return None
        body = arguments.get("content") or arguments.get("newText")
        if isinstance(body, str) and body.strip():
            return f"{path.strip()}\n\n{body}"
        return path.strip()
    if name == "skill_read" and isinstance(arguments.get("name"), str):
        return f"skill://{arguments['name']}"
    return None


def plain_output(name, output):
    """Command or file results without the transport envelope; None keeps JSON."""
    if not isinstance(output, dict):
        return None
    streams = [output.get("stdout"), output.get("stderr")]
    if "exitCode" in output and all(item is None or isinstance(item, str) for item in streams):
        return "\n\n".join(
            item.strip("\n") for item in streams if isinstance(item, str) and item.strip()
        )
    for field in ENTRY_FIELDS:
        entries = output.get(field)
        if isinstance(entries, list):
            lines = [
                entry["command"]
                for entry in entries
                if isinstance(entry, dict)
                and isinstance(entry.get("command"), str)
                and entry["command"].strip()
            ]
            if lines:
                return "\n".join(lines)
    if isinstance(output.get("error"), str):
        feedback = output.get("feedback")
        return (
            output["error"] + f"\n{feedback}"
            if isinstance(feedback, str) and feedback.strip()
            else output["error"]
        )
    if (
        name in PATH_TOOLS
        and output.get("encoding") == "utf-8"
        and isinstance(output.get("data"), str)
    ):
        return output["data"]
    if name == "skill_read" and isinstance(output.get("text"), str):
        return output["text"]
    return None


def payload(name, arguments, output, *, input_limit=2000, output_limit=4000):
    """Readable input/output previews, falling back to redacted JSON per side."""
    readable = plain_input(name, arguments)
    readable_input = _bounded(redact_text(readable), input_limit) if readable is not None else None
    readable_output = plain_output(name, output)
    return {
        "input": readable_input or preview(arguments, limit=input_limit),
        "output": (
            _bounded(redact_text(readable_output), output_limit)
            if readable_output is not None
            else (preview(output, limit=output_limit) if output is not None else None)
        ),
    }


def summary(arguments):
    """One line naming what a step did, so a collapsed row is worth reading."""
    if isinstance(arguments, dict):
        for value in (_command(arguments), arguments.get("path"), arguments.get("query")):
            if isinstance(value, str) and value.strip():
                return _line(value)[:SUMMARY_LENGTH]
    return None
