"""Compatibility for scripts/dev until PR-14b moves the scripts to eval/."""

from roami_agent.app import evaluation_cli as main

__all__ = ["main"]
