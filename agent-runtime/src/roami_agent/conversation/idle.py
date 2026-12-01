"""Admission checks for work that can only run on an idle conversation."""

from roami_agent.storage.transcript_repository import assert_main_idle

__all__ = ["assert_main_idle"]
