"""Shared SQL predicates for memories that may be shown to a user or agent."""

FORGOTTEN_PROMOTED_PREFERENCE = (
    "EXISTS (SELECT 1 FROM memory_edges p JOIN memory_records g ON g.id=p.derived_id "
    "JOIN context_omissions o ON o.source_memory_id=g.id AND o.owner_id=r.owner_id "
    "JOIN memory_sources s ON s.memory_id=r.id AND s.message_id=o.message_id "
    "WHERE p.parent_id=r.id AND r.kind='preference' AND g.kind='preference' "
    "AND g.owner_id=r.owner_id AND g.conversation_id IS NULL AND g.project_id IS NULL "
    "AND g.task_id IS NULL)"
)

OMITTED_SOURCE = (
    "NOT EXISTS (SELECT 1 FROM memory_sources s "
    "JOIN context_omissions o ON o.message_id=s.message_id AND o.owner_id=r.owner_id "
    "WHERE s.memory_id=r.id)"
)

INVALID_ARTIFACT_SOURCE = (
    "NOT EXISTS (SELECT 1 FROM memory_sources s LEFT JOIN artifacts a ON a.id=s.artifact_id "
    "WHERE s.memory_id=r.id AND s.artifact_id IS NOT NULL "
    "AND (a.id IS NULL OR a.deleted_ms IS NOT NULL OR a.owner_id!=r.owner_id))"
)

VALID_WINDOW = (
    "r.valid_from_ms<=? "
    "AND (r.valid_until_ms IS NULL OR r.valid_until_ms>?) "
    "AND (r.expires_ms IS NULL OR r.expires_ms>?)"
)
ACTIVE_VALID = "r.state='active' AND " + VALID_WINDOW
ACTIVE_VISIBLE = (
    ACTIVE_VALID
    + " AND NOT "
    + FORGOTTEN_PROMOTED_PREFERENCE
    + " AND "
    + OMITTED_SOURCE
    + " AND "
    + INVALID_ARTIFACT_SOURCE
)


def like_escape(value):
    return value.replace("\\", "\\\\").replace("%", "\\%").replace("_", "\\_")
