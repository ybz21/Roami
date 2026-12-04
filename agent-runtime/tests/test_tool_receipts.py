"""The host pages tool evidence without a tool-specific result schema."""

import json

from roami_agent.conversation.transcript import Conversations
from roami_agent.coordinator.tool_evidence import ToolEvidence
from roami_agent.protocol.serialization import encoded
from roami_agent.spi import ActionApprovalLedger
from roami_agent.storage.transcript_repository import message


async def test_receipt_pages_keep_opaque_payloads_within_the_owned_turn(store):
    def check(db):
        conversation = Conversations._new(db, "alice", "Review")
        cid, branch = conversation["id"], conversation["active_branch_id"]
        db.execute(
            "INSERT INTO turns(id,conversation_id,branch_id,trigger_kind,state,created_ms) "
            "VALUES('turn',?,?,'user','running',1)",
            (cid, branch),
        )

        def tool_result(ident, args, body):
            issuer = message(db, cid, branch, "assistant", {}, turn_id="turn")
            output = message(db, cid, branch, "tool", {"text": encoded(body)}, turn_id="turn")
            db.execute(
                "INSERT INTO tool_calls(id,turn_id,assistant_message_id,result_message_id,tool_name,"
                "arguments_json,effect,state,idempotency_key,created_ms,updated_ms) "
                "VALUES(?,'turn',?,?,'inspect_build',?,'read','succeeded',?,1,1)",
                (ident, issuer, output, encoded(args), "key:" + ident),
            )

        first = {"steps": [{"exit": 0, "checksum": "a"}]}
        second = ["directory", {"manifest": ["a", "b"]}]
        tool_result("first", {"build": "a"}, first)
        tool_result("second", {"trace": 42}, second)
        reviewer = message(db, cid, branch, "assistant", {}, turn_id="turn")
        tool_result("later", {}, {"resultAfterReview": True})
        evidence = ToolEvidence(db, {"owner_id": "alice", "turn_id": "turn"})
        assert [row["id"] for row in evidence.receipts("inspect_build", limit=2)] == [
            "later",
            "second",
        ]
        page = ActionApprovalLedger.tool_results(
            db, "alice", "turn", "inspect_build", before_message=reviewer, limit=1
        )
        assert json.loads(json.loads(page[0]["body"])["text"]) == second
        assert json.loads(page[0]["arguments_json"]) == {"trace": 42}
        older = ActionApprovalLedger.tool_results(
            db,
            "alice",
            "turn",
            "inspect_build",
            before_message=reviewer,
            before_sequence=page[0]["sequence"],
            limit=1,
        )
        assert json.loads(json.loads(older[0]["body"])["text"]) == first
        assert ActionApprovalLedger.tool_results(db, "bob", "turn", "inspect_build") == []

    await store.call(check, write=True)
