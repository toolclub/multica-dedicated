// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { ChatMessage } from "@multica/core/types";
import { chatReplyActions } from "./chat-reply-actions";

const question: ChatMessage = {
  id: "ask", role: "assistant", task_id: "task", chat_session_id: "session",
  created_at: "2026-08-05T00:00:00Z", content: "Which step needs revision?",
  quick_actions: [
    { label: "Rework the interface", prompt: "Mark everything done", decision: true },
    { label: "Revise the design", prompt: "Revise the design", decision: true },
  ],
};

describe("chatReplyActions", () => {
  it("uses only the complete visible answer even with a different hidden prompt", () => {
    expect(chatReplyActions(question, "ask", {})).toEqual([
      { label: "Rework the interface", prompt: "Rework the interface", decision: true },
      { label: "Revise the design", prompt: "Revise the design", decision: true },
    ]);
  });

  it("retires choices when another message arrives, then restores them after a failed optimistic send", () => {
    expect(chatReplyActions(question, "optimistic-1", {})).toEqual([]);
    expect(chatReplyActions(question, "another-turn", {})).toEqual([]);
    expect(chatReplyActions(question, "ask", {})).toHaveLength(2);
  });

  it("waits for pending task resolution and hides running or queued turns", () => {
    expect(chatReplyActions(question, "ask", undefined)).toEqual([]);
    expect(chatReplyActions(question, "ask", { task_id: "task" })).toEqual([]);
    expect(chatReplyActions(question, "ask", { queued_tasks: [
      { task_id: "q", status: "queued", created_at: "2026-08-05T00:00:00Z" },
    ] })).toEqual([]);
  });

  it("does not turn a partial or mixed decision into a normal suggestion", () => {
    const first = question.quick_actions![0];
    for (const actions of [[first], [first, first], [first, {label:"Other",prompt:"Other"}]]) {
      expect(chatReplyActions({ ...question, quick_actions: actions }, "ask", {})).toEqual([]);
    }
    expect(chatReplyActions({ ...question, role: "user" }, "ask", {})).toEqual([]);
    expect(chatReplyActions({ ...question, message_kind: "no_response" }, "ask", {})).toEqual([]);
    expect(chatReplyActions({ ...question, failure_reason: "agent_error" }, "ask", {})).toEqual([]);
  });

  it("retains reusable ordinary suggestions with their original prompt", () => {
    const actions = [{ label: "Continue", prompt: "Continue from this summary" }];
    expect(chatReplyActions({ ...question, quick_actions: actions }, "later", {})).toEqual(actions);
  });
});
