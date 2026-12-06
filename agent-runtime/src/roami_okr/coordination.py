"""Project guidance for admitted daily coordination turns."""


def daily_guidance(value):
    if not value.get("scheduleTrigger") or not value["delegation"].get("projectId"):
        return ""
    return (
        "Start with swarm_project_context view=guidance for the current revision and file index. "
        "Use the scoped read tool for the workflow, the declared daily Skill and the current phase prompt. "
        "For a phase that publishes, check the project's reviewed-version references and known platform receipts "
        "before taking unrelated historical work. Use the reviewed-version and release steps declared by the "
        "project's own workflow Skill when the stored authority allows them; the host exposes no channel-specific "
        "release tool. References alone grant no permission. "
        "A native member using the same workspace can start only after this Main turn ends. "
        "Once that member's next step is queued, return promptly with the dispatch receipt so the host "
        "can admit the worker and continue when its result arrives. "
        "Use view=full only when a decision needs the complete workspace. "
        "The standard bundle uses .roami/okr/skills/daily-operations/SKILL.md, "
        "with .roami/okr/skills/daily-operations/prompts/kickoff.md for kickoff and "
        ".roami/okr/skills/daily-operations/prompts/review.md for reflection. Read these as "
        "project files, not guessed skill:// names; a phase prompt does not replace the Skill body. "
        "Customized projects use their declared paths. Resolve package-relative prompt paths "
        "from the directory containing SKILL.md, not from .roami/okr/. "
        "Never construct a file path from an arbitrary slot. "
        "For reflection authorized by the stored goal, use swarm_project_review "
        "at the current revision to save a truthful reflection. Append only new verified "
        "knowledge with swarm_memory_write, using the sha256 just read from swarm_memory_read, "
        "then reread its receipt. These batch wrappers preserve append and review identities; "
        "ordinary project write operations are unavailable in this batch. No new knowledge means no "
        "duplicate memory append. Evidence of an earlier action or a group progress post "
        "is not a saved reflection. "
        "Keep unknown data unknown and report missing workflow or capabilities accurately; "
        "none of these steps expands the authorized scope. "
    )
