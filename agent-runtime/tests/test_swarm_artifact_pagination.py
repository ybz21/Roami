import json

from test_swarm_main_verification import invoke, read, verify
from test_swarm_main_verification import review_case as review_case_fixture

review_case = review_case_fixture


async def test_overlong_unicode_line_can_be_read_and_independently_verified(review_case):
    runtime, turn, binding, args, _ = review_case
    body = json.dumps({"records": "真实数据与来源" * 15000}, ensure_ascii=False).encode()
    artifact = await runtime.artifacts.put(
        "alice",
        body,
        mime_type="application/json",
        name="context.json",
        task_id=args["taskId"],
        metadata={"runId": args["runId"]},
    )
    args = {**args, "artifactIds": [artifact["id"]]}
    page = await read(runtime, turn, binding, artifact)
    assert page["truncated"] and page["hasMore"]
    assert page["nextRead"] == {"offset": 0, "limit": 16000}
    assert (await verify(runtime, turn, binding, args))["error"] == "SWARM_ARTIFACT_REVIEW_REQUIRED"
    chunks = []
    while page["nextRead"] is not None:
        page = await read(runtime, turn, binding, artifact, **page["nextRead"])
        assert page["paginationUnit"] == "bytes" and page["encoding"] == "utf-8"
        assert "\ufffd" not in page["text"]
        chunks.append(page["text"].encode())
    assert b"".join(chunks) == body
    assert (await verify(runtime, turn, binding, args))["state"] == "succeeded"


async def test_review_resume_points_to_last_contiguous_utf8_byte(review_case):
    runtime, turn, binding, args, _ = review_case
    prefix = b'{"records":"'
    body = prefix + b"a" * (15999 - len(prefix)) + "界".encode() + b"b" * 20000 + b'"}'
    artifact = await runtime.artifacts.put(
        "alice",
        body,
        mime_type="application/json",
        name="utf8-boundary.json",
        task_id=args["taskId"],
        metadata={"runId": args["runId"]},
    )
    args = {**args, "artifactIds": [artifact["id"]]}
    first = await read(runtime, turn, binding, artifact, offset=0, limit=16000)
    assert first["nextOffset"] == 15999
    misaligned = await read(runtime, turn, binding, artifact, offset=16000, limit=16000)
    assert misaligned["encoding"] == "base64"
    next_read = {"offset": 16002, "limit": 16000}
    while next_read:
        page = await read(runtime, turn, binding, artifact, **next_read)
        assert page["encoding"] == "utf-8"
        next_read = page["nextRead"]

    rejected = await verify(runtime, turn, binding, args)
    assert rejected["error"] == "SWARM_ARTIFACT_REVIEW_REQUIRED"
    issue = rejected["unreviewedArtifacts"][0]
    assert issue["nextTextRead"] == {
        "path": "artifact://" + artifact["id"],
        "offset": 15999,
        "limit": 3,
        "paginationUnit": "bytes",
    }
    bridge = await invoke(runtime, turn, binding, "read", issue["nextTextRead"])
    assert bridge["text"] == "界"
    assert (await verify(runtime, turn, binding, args))["state"] == "succeeded"
