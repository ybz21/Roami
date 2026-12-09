import { spawnSync } from "node:child_process";

const SUBSCRIBED_EVENTS = [
  "session.created",
  "session.inbox.enqueued",
  "session.inbox.delivered",
  "session.inbox.cancelled",
  "session.tool.called",
  "session.tool.success",
  "session.tool.failed",
  "session.text.ended",
  "session.execution.succeeded",
  "session.execution.failed",
  "session.execution.interrupted",
  "session.deleted",
];

function validCallback(value) {
  return (
    Array.isArray(value) &&
    value.length > 0 &&
    value.every((part) => typeof part === "string" && part.length > 0)
  );
}

export default {
  id: "roami.lifecycle",
  setup(ctx) {
    const callback = ctx?.options?.callback;
    if (!validCallback(callback)) {
      return () => {};
    }

    const controller = new AbortController();
    const sessions = new Map();
    const childSessions = new Set();

    const emit = (payload) => {
      try {
        spawnSync(callback[0], callback.slice(1), {
          input: JSON.stringify(payload),
          timeout: 5000,
          stdio: ["pipe", "ignore", "ignore"],
        });
      } catch {}
    };

    const ensureSession = (sessionID) => {
      let state = sessions.get(sessionID);
      if (!state) {
        state = {
          turnID: "",
          prompt: "",
          assistantID: "",
          textParts: [],
          pendingInbox: new Map(),
        };
        sessions.set(sessionID, state);
      }
      return state;
    };

    const handleEvent = (ev) => {
      const type = ev?.type;
      const data = ev?.data;
      const sessionID = typeof data?.sessionID === "string" ? data.sessionID : "";
      if (!type || !sessionID) {
        return;
      }

      if (type === "session.created") {
        // Child subagent sessions must not overwrite or complete the root session lifecycle.
        if (typeof data.parentID === "string" && data.parentID.length > 0) {
          childSessions.add(sessionID);
          return;
        }
        ensureSession(sessionID);
        emit({ hook_event_name: "SessionStart", session_id: sessionID });
        return;
      }

      if (childSessions.has(sessionID)) {
        if (type === "session.deleted") {
          childSessions.delete(sessionID);
        }
        return;
      }

      switch (type) {
        case "session.inbox.enqueued": {
          // Buffer queued user inputs until delivery so an in-flight turn is never overwritten.
          if (data.item?.type !== "user" || typeof data.inboxID !== "string" || !data.inboxID) {
            return;
          }
          const state = ensureSession(sessionID);
          const prompt = typeof data.item?.payload?.text === "string" ? data.item.payload.text : "";
          state.pendingInbox.set(data.inboxID, { prompt });
          return;
        }
        case "session.inbox.delivered": {
          if (typeof data.inboxID !== "string" || !data.inboxID) {
            return;
          }
          const state = sessions.get(sessionID);
          const pending = state?.pendingInbox.get(data.inboxID);
          if (!pending) {
            return;
          }
          state.pendingInbox.delete(data.inboxID);
          state.turnID = data.inboxID;
          state.prompt = pending.prompt;
          state.assistantID = "";
          state.textParts = [];
          emit({
            hook_event_name: "UserPromptSubmit",
            session_id: sessionID,
            turn_id: state.turnID,
            prompt: state.prompt,
          });
          return;
        }
        case "session.inbox.cancelled": {
          if (typeof data.inboxID !== "string" || !data.inboxID) {
            return;
          }
          sessions.get(sessionID)?.pendingInbox.delete(data.inboxID);
          return;
        }
        case "session.tool.called": {
          const state = sessions.get(sessionID);
          if (!state?.turnID || typeof data.id !== "string" || !data.id) {
            return;
          }
          emit({
            hook_event_name: "PreToolUse",
            session_id: sessionID,
            turn_id: state.turnID,
            tool_use_id: data.id,
          });
          return;
        }
        case "session.tool.success":
        case "session.tool.failed": {
          const state = sessions.get(sessionID);
          if (!state?.turnID || typeof data.id !== "string" || !data.id) {
            return;
          }
          emit({
            hook_event_name: "PostToolUse",
            session_id: sessionID,
            turn_id: state.turnID,
            tool_use_id: data.id,
          });
          return;
        }
        case "session.text.ended": {
          const state = sessions.get(sessionID);
          if (!state || typeof data.text !== "string") {
            return;
          }
          const assistantID = typeof data.assistantMessageID === "string" ? data.assistantMessageID : "";
          if (assistantID && assistantID !== state.assistantID) {
            state.assistantID = assistantID;
            state.textParts = [];
          }
          state.textParts.push(data.text);
          return;
        }
        case "session.execution.succeeded": {
          const state = sessions.get(sessionID);
          if (!state?.turnID) {
            return;
          }
          emit({
            type: "opencode.execution.succeeded",
            session_id: sessionID,
            turn_id: state.turnID,
            "input-messages": [state.prompt],
            "last-assistant-message": state.textParts.join("\n").trim(),
          });
          return;
        }
        case "session.execution.failed": {
          const state = sessions.get(sessionID);
          if (!state?.turnID) {
            return;
          }
          emit({
            type: "opencode.execution.failed",
            hook_event_name: "Interrupt",
            session_id: sessionID,
            turn_id: state.turnID,
          });
          return;
        }
        case "session.execution.interrupted": {
          const state = sessions.get(sessionID);
          if (!state?.turnID) {
            return;
          }
          emit({
            type: "opencode.execution.interrupted",
            hook_event_name: "Interrupt",
            session_id: sessionID,
            turn_id: state.turnID,
          });
          return;
        }
        case "session.deleted": {
          sessions.delete(sessionID);
          emit({ hook_event_name: "SessionEnd", session_id: sessionID });
          return;
        }
      }
    };

    (async () => {
      try {
        for await (const ev of ctx.event.subscribe({
          types: SUBSCRIBED_EVENTS,
          signal: controller.signal,
        })) {
          handleEvent(ev);
        }
      } catch {}
    })();

    return () => controller.abort();
  },
};
