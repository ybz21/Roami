"""Compatibility for scripts/dev until PR-14b moves the scripts to eval/."""

from roami_agent.app import run_conversation_scenario as run_conversation

__all__ = ["run_conversation"]
