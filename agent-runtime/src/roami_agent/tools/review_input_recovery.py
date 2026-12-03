"""Correct rejected review inputs without changing admission or granting authority."""

RECOVERY = {
    "SWARM_ARTIFACT_REVIEW_REQUIRED": (
        "Check unreviewedArtifacts. For text_read_required, read the complete UTF-8 text "
        "with read artifact://ID (artifact_read) in this Main turn, then verify in a later "
        "assistant message. A filesystem file_read is not a retained-artifact read. "
        "If nextTextRead is present, call read with those exact arguments and "
        "retry verification to reuse already-read pages. "
        "For unsupported_text_type, choose current-run text only if it satisfies the task's "
        "declared deliverables. If binary is required, use its supported host or UI review. "
        "Keep the original task/revision/run and actual artifacts."
    ),
    "SWARM_DELIVERABLE_EVIDENCE_REQUIRED": (
        "Call task_status with the exact taskId for reviewEvidence and inspect which retained "
        "current-run artifacts meet the declared deliverables. "
        "Select nonempty current-run artifactIds that meet those requirements, read their full "
        "text with read artifact://ID, then verify. If reviewEvidence.hasMore is true, "
        "inspect the same task and run in swarm_status for the remaining artifacts. "
        "Missing evidence or binary/external-action "
        "review needs its supported host/UI path; do not remove requirements or claim success."
    ),
}


def review_input_recovery(code):
    return RECOVERY.get(code)
