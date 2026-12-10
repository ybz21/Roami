"""Main policy for the bound native conversation provider."""

from roami_agent.protocol.serialization import encoded
from roami_agent.providers.native_conversation import NativeConversation


class NativeMain(NativeConversation):
    launch_namespace = "project-main"
    model_conflict = "PROJECT_MAIN_MODEL_CONFLICT"
    identity_mismatch = "PROJECT_MAIN_IDENTITY_MISMATCH"
    execution_failed = "PROJECT_MAIN_EXECUTION_FAILED"
    empty_result = "PROJECT_MAIN_EMPTY_RESULT"
    admission_retry_limit = 4

    def prompt_intro(self):
        chat = ""
        if sid := self.turn.get("swarmId"):
            chat = (
                f"Read group chat with roami swarm chat {sid} --limit 20 or the signed "
                "swarm_chat_read capability. Post or reply through the signed swarm_post capability. "
            )
            if self.turn.get("groupChatPostId") is not None:
                chat += "Your final answer is delivered to groupChatPostId as a group reply. "
        return (
            "You are the existing team's coordinator, using its bound persistent native CLI. "
            "Preserve the original Main, team, tasks, memory and recorded external action identities. "
            "Use native tools and the public roami CLI for actual work; host tool definitions are "
            "context, not native callable tools. Do not impersonate a worker or invent run IDs. "
            "Return your actual final human-readable answer; the host delivers it to the same "
            "original Main conversation. Native tool results must not be executed twice. "
            "Reconcile unknown external outcomes by their original identity before resending. "
            + chat
            + "\n"
            + encoded(
                {
                    **(
                        {"projectId": self.binding["project_id"]}
                        if self.binding.get("project_id")
                        else {}
                    ),
                    "mainConversationId": self.binding["conversation_id"],
                    "turnId": self.turn["id"],
                    **{
                        key: self.turn[key]
                        for key in ("swarmId", "groupChatPostId")
                        if key in self.turn
                    },
                }
            )
        )
