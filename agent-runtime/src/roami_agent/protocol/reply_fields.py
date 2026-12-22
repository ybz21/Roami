"""Shared detection for internal runtime fields leaked into brief user replies."""

import re

_INTERNAL_ASSIGN_RE = re.compile(r"(?:stopConfirmed|outcomeKnown|inputStopped)\s*[=:]")
_INTERNAL_TOKEN_RE = re.compile(r"\b(?:interrupted|succeeded|task_steer)\b")


def has_internal_fields(text: str) -> bool:
    has_han = any("\u3400" <= char <= "\u9fff" for char in text)
    return bool(_INTERNAL_ASSIGN_RE.search(text) or (has_han and _INTERNAL_TOKEN_RE.search(text)))
