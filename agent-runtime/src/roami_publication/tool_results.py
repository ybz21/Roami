"""Interpret product tool results after the host proves their turn and sequence."""

import json

from roami_agent.spi import ActionApprovalLedger


def receipts(page):
    before = None
    while batch := page(before):
        yield from batch
        before = batch[-1]["sequence"]


def result_receipts(db, owner, turn, name, *, before_message=None, conversation=None):
    return receipts(
        lambda before: ActionApprovalLedger.tool_results(
            db,
            owner,
            turn,
            name,
            before_message=before_message,
            before_sequence=before,
            conversation=conversation,
        )
    )


def arguments(receipt):
    try:
        value = json.loads(receipt["arguments_json"])
    except (ValueError, TypeError):
        return {}
    return value if isinstance(value, dict) else {}


def result(receipt):
    try:
        value = json.loads(json.loads(receipt["body"])["text"])
    except (TypeError, ValueError, KeyError):
        return {}
    return value if isinstance(value, dict) else {}


def media_results(page, operation, version, *, artifact=None):
    for call in page:
        args = arguments(call)
        if (
            args.get("operation") == operation
            and args.get("versionId") == version
            and (artifact is None or args.get("artifactId") == artifact)
        ):
            yield call
