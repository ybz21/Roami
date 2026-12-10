"""Run L2 replacement under the admitted turn's existing workspace reservation."""

from roami_agent.protocol.errors import DomainError, public_error_code
from roami_agent.protocol.identity import identity, now_ms
from roami_agent.providers.native_revival import (
    MISSING,
    REBUILDABLE_BINDING_CODES,
    prepare_rebuild,
    prepare_revival,
)
from roami_agent.storage import swarm_recovery_attempts as attempts
from roami_agent.storage.swarm_goal_pulse import SELF_HEAL_EXHAUSTED
from roami_agent.storage.swarm_recovery_evidence import pending


async def recover_turn_binding(database, command, original, *, check, bind, target, reason=MISSING):
    await database.call(check)
    if reason == MISSING:
        try:
            proof = await prepare_revival(command, original)
        except DomainError as exc:
            if exc.code not in REBUILDABLE_BINDING_CODES:
                raise
            reason = exc.code
        else:

            def commit_revival(db):
                return bind(db, proof, check(db), rebuilt=False)

            return await database.call(commit_revival, write=True)
    elif reason not in REBUILDABLE_BINDING_CODES:
        raise DomainError(reason, 409)

    fence = identity()

    def check_rebuild(db):
        teams = check(db)
        if any(pending(db, team) for team in teams):
            raise DomainError("SESSION_RECOVERY_OUTCOME_UNRESOLVED", 409)
        return teams

    def claim(db):
        team_ids = tuple(team["id"] for team in check_rebuild(db))
        stamp = now_ms()
        recent = max(
            (
                attempts.recent_attempt_count(
                    db, sid, target, attempts.REBUILD_STARTED_STEP, stamp, None
                )
                for sid in team_ids
            ),
            default=0,
        )
        for sid in team_ids:
            if recent >= attempts.SELF_HEAL_MAX_ATTEMPTS:
                attempts.record(
                    db,
                    sid,
                    fence,
                    attempts.REBUILD_STEP,
                    "blocked",
                    stamp=stamp,
                    target=target,
                    reason=reason,
                    code=SELF_HEAL_EXHAUSTED,
                    recentAttempts=recent,
                    windowMs=attempts.SELF_HEAL_WINDOW_MS,
                    limit=attempts.SELF_HEAL_MAX_ATTEMPTS,
                )
            else:
                attempts.record(
                    db,
                    sid,
                    fence,
                    attempts.REBUILD_STARTED_STEP,
                    "ok",
                    stamp=stamp,
                    target=target,
                    reason=reason,
                    sourceKey=original["launch_key"],
                    previousSessionId=original["session_id"],
                )
        return team_ids, recent >= attempts.SELF_HEAL_MAX_ATTEMPTS

    team_ids, exhausted = await database.call(claim, write=True)
    if exhausted:
        raise DomainError(SELF_HEAL_EXHAUSTED, 409)
    detail = {}

    def record(db, status, **fields):
        for sid in team_ids:
            attempts.record(
                db,
                sid,
                fence,
                attempts.REBUILD_STEP,
                status,
                target=target,
                reason=reason,
                **fields,
            )

    def commit(db):
        scope = check_rebuild(db)
        if tuple(team["id"] for team in scope) != team_ids:
            raise DomainError("SESSION_RECOVERY_BINDING_CONFLICT", 409)
        result = bind(db, proof, scope, rebuilt=True)
        record(db, "ok", **detail)
        return result

    try:
        proof = await prepare_rebuild(command, original, fence=fence, recovery_receipt=detail)
        return await database.call(commit, write=True)
    except (DomainError, OSError, TimeoutError) as exc:
        code = public_error_code(getattr(exc, "code", None)) or "SESSION_RECOVERY_UNCONFIRMED"
        await database.call(lambda db: record(db, "blocked", code=code), write=True)
        raise
