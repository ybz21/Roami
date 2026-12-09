import { spawnSync } from "node:child_process";
import { randomUUID } from "node:crypto";

const CALLBACK_ARGV = __ROAMI_PI_CALLBACK_ARGV__;
const CALLBACK_TIMEOUT_MS = 5000;
const MAX_ASSISTANT_SUMMARY_CHARS = 32000;
const SETTLEMENT_ENTRY_TYPE = "roami.settlement";

function sessionIdOf(ctx) {
  const id = ctx?.sessionManager?.getSessionId?.();
  return typeof id === "string" ? id : "";
}

function extractAssistantText(message) {
  if (!message || message.role !== "assistant") {
    return "";
  }
  if (typeof message.content === "string") {
    return message.content;
  }
  if (!Array.isArray(message.content)) {
    return "";
  }
  const parts = [];
  for (const part of message.content) {
    if (part && part.type === "text" && typeof part.text === "string" && part.text.length > 0) {
      parts.push(part.text);
    }
  }
  return parts.join("\n");
}

function truncateText(text, limit) {
  if (typeof text !== "string" || text.length <= limit) {
    return text || "";
  }
  return text.slice(0, limit);
}

function classifySettlement(abortedField, lastStopReason) {
  // Only an explicit boolean false from Pi >= 1.1.0 can qualify as non-aborted.
  if (typeof abortedField !== "boolean") {
    return {
      aborted: null,
      stopReason: lastStopReason || "unknown",
      outcome: "unknown",
      eventSource: "invalid_aborted",
      notificationType: "missing_aborted",
    };
  }
  if (abortedField === true) {
    return {
      aborted: true,
      stopReason: "aborted",
      outcome: "aborted",
      eventSource: "aborted",
      notificationType: "aborted",
    };
  }
  const stopReason = lastStopReason || "unknown";
  let outcome = "unknown";
  switch (stopReason) {
    case "stop":
      outcome = "succeeded";
      break;
    case "error":
      outcome = "failed";
      break;
    case "length":
      outcome = "length";
      break;
    case "deferred":
      outcome = "deferred";
      break;
    case "aborted":
      outcome = "aborted";
      break;
  }
  return {
    aborted: false,
    stopReason,
    outcome,
    eventSource: stopReason,
    notificationType: outcome,
  };
}

function sendEvent(payload) {
  if (!Array.isArray(CALLBACK_ARGV) || CALLBACK_ARGV.length === 0) {
    return null;
  }
  try {
    const result = spawnSync(CALLBACK_ARGV[0], CALLBACK_ARGV.slice(1), {
      input: JSON.stringify(payload),
      encoding: "utf8",
      timeout: CALLBACK_TIMEOUT_MS,
      stdio: ["pipe", "pipe", "ignore"],
    });
    const stdout = typeof result.stdout === "string" ? result.stdout.trim() : "";
    if (!stdout) {
      return null;
    }
    return JSON.parse(stdout);
  } catch {
    return null;
  }
}

export default function (pi) {
  let activeRun = null;

  pi.on("session_start", async (event, ctx) => {
    activeRun = null;
    const sessionId = sessionIdOf(ctx);
    if (!sessionId) {
      return;
    }
    sendEvent({
      type: "session_start",
      hook_event_name: "SessionStart",
      source: typeof event?.reason === "string" ? event.reason : "startup",
      session_id: sessionId,
    });
  });

  // Mid-stream steer/follow-up input alters the active turn scope; report it so the host fails closed.
  pi.on("input", async (event, ctx) => {
    if (event?.streamingBehavior !== "steer" && event?.streamingBehavior !== "followUp") {
      return { action: "continue" };
    }
    const sessionId = sessionIdOf(ctx);
    if (!sessionId) {
      return { action: "continue" };
    }
    sendEvent({
      type: "before_agent_start",
      hook_event_name: "UserPromptSubmit",
      source: event.streamingBehavior,
      session_id: sessionId,
      turn_id: randomUUID(),
      prompt: typeof event?.text === "string" ? event.text : "",
    });
    return { action: "continue" };
  });

  pi.on("before_agent_start", async (event, ctx) => {
    const sessionId = sessionIdOf(ctx);
    if (!sessionId) {
      return;
    }
    const turnId = randomUUID();
    const messageType = typeof event?.messageType === "string" ? event.messageType : "user";
    const prompt = messageType === "user" && typeof event?.prompt === "string" ? event.prompt : "";
    activeRun = {
      turnId,
      prompt,
      lastStopReason: "",
      lastAssistantText: "",
    };
    sendEvent({
      type: "before_agent_start",
      hook_event_name: "UserPromptSubmit",
      source: messageType,
      session_id: sessionId,
      turn_id: turnId,
      prompt,
    });
  });

  pi.on("tool_call", async (event, ctx) => {
    const sessionId = sessionIdOf(ctx);
    if (!sessionId || !activeRun) {
      return;
    }
    const toolCallId = typeof event?.toolCallId === "string" ? event.toolCallId : "";
    const parentToolCallId =
      typeof event?.parentToolCallId === "string" ? event.parentToolCallId : "";
    const response = sendEvent({
      type: "tool_call",
      hook_event_name: "PreToolUse",
      source: parentToolCallId,
      session_id: sessionId,
      turn_id: activeRun.turnId,
      tool_use_id: toolCallId,
    });
    if (response?.hookSpecificOutput?.permissionDecision === "deny") {
      return {
        block: true,
        reason:
          typeof response.hookSpecificOutput.permissionDecisionReason === "string" &&
          response.hookSpecificOutput.permissionDecisionReason.length > 0
            ? response.hookSpecificOutput.permissionDecisionReason
            : "The Roami task was cancelled; finish without starting another tool.",
      };
    }
  });

  pi.on("tool_execution_end", async (event, ctx) => {
    const sessionId = sessionIdOf(ctx);
    if (!sessionId || !activeRun) {
      return;
    }
    const toolCallId = typeof event?.toolCallId === "string" ? event.toolCallId : "";
    const parentToolCallId =
      typeof event?.parentToolCallId === "string" ? event.parentToolCallId : "";
    sendEvent({
      type: "tool_execution_end",
      hook_event_name: "PostToolUse",
      source: parentToolCallId,
      session_id: sessionId,
      turn_id: activeRun.turnId,
      tool_use_id: toolCallId,
    });
  });

  pi.on("message_end", async (event) => {
    if (!activeRun || event?.message?.role !== "assistant") {
      return;
    }
    if (typeof event.message.stopReason === "string") {
      activeRun.lastStopReason = event.message.stopReason;
    }
    activeRun.lastAssistantText = extractAssistantText(event.message);
  });

  pi.on("turn_end", async (event) => {
    if (!activeRun || event?.message?.role !== "assistant") {
      return;
    }
    if (typeof event.message.stopReason === "string") {
      activeRun.lastStopReason = event.message.stopReason;
    }
    const text = extractAssistantText(event.message);
    if (text) {
      activeRun.lastAssistantText = text;
    }
  });

  pi.on("agent_settled", async (event, ctx) => {
    const sessionId = sessionIdOf(ctx);
    const run = activeRun;
    activeRun = null;
    if (!sessionId || !run) {
      return;
    }
    const settled = classifySettlement(event?.aborted, run.lastStopReason);
    // Persist settlement proof on the active branch before firing the callback so lost callbacks remain reconcilable.
    try {
      if (typeof pi.appendEntry === "function") {
        pi.appendEntry(SETTLEMENT_ENTRY_TYPE, {
          version: 1,
          sessionId,
          turnId: run.turnId,
          aborted: settled.aborted,
          stopReason: settled.stopReason,
          outcome: settled.outcome,
        });
      }
    } catch {
      // Fail closed on transcript reconciliation if persistence fails.
    }
    sendEvent({
      type: "agent_settled",
      hook_event_name: "agent_settled",
      source: settled.eventSource,
      notification_type: settled.notificationType,
      session_id: sessionId,
      turn_id: run.turnId,
      "input-messages": [run.prompt],
      "last-assistant-message": truncateText(run.lastAssistantText, MAX_ASSISTANT_SUMMARY_CHARS),
    });
  });

  pi.on("session_shutdown", async (event, ctx) => {
    activeRun = null;
    const sessionId = sessionIdOf(ctx);
    if (!sessionId) {
      return;
    }
    sendEvent({
      type: "session_shutdown",
      hook_event_name: "SessionEnd",
      source: typeof event?.reason === "string" ? event.reason : "quit",
      session_id: sessionId,
    });
  });
}
