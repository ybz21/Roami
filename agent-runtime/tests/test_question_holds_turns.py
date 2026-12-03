"""An open question holds the conversation until the user answers."""

from roami_agent.app import Runtime
from roami_agent.storage.database import row


class SilentModel:
    model = "question-hold-fixture"

    async def stream(self, messages, tools):
        raise AssertionError("the model must not run while a question is open")
        yield


async def claim(runtime, turn_id):
    job = await runtime.db.call(
        lambda db: row(
            db, "SELECT * FROM jobs WHERE kind='turn.run' AND aggregate_id=?", (turn_id,)
        )
    )
    return await runtime.mailbox.claim(job)


async def job_state(runtime, turn_id):
    return await runtime.db.call(
        lambda db: row(
            db,
            "SELECT state,available_ms FROM jobs WHERE kind='turn.run' AND aggregate_id=?",
            (turn_id,),
        )
    )


async def test_a_queued_earlier_request_waits_behind_an_open_question(store):
    runtime = Runtime(store, SilentModel())
    try:
        conversation = await runtime.conversations.create("alice")
        cid = conversation["id"]
        first = await runtime.conversations.accept("alice", cid, "first", "Do the first thing")
        second = await runtime.conversations.accept("alice", cid, "second", "Do the second thing")

        turn = await claim(runtime, second["turnId"])
        mid = await runtime.journal.start(turn)
        await runtime.journal.finish(
            turn,
            mid,
            "Which variant?",
            [],
            None,
            1,
            final=True,
            completion=None,
            question={"prompt": "Which variant?", "options": [{"label": "A"}, {"label": "B"}]},
        )

        assert await claim(runtime, first["turnId"]) is None
        held = await job_state(runtime, first["turnId"])
        assert held["state"] == "queued" and held["available_ms"] > 0

        answer = await runtime.conversations.accept("alice", cid, "answer", "A")
        assert (await claim(runtime, answer["turnId"]))["id"] == answer["turnId"]
    finally:
        await runtime.close()
