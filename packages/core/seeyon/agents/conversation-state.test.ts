// @vitest-environment node
import { beforeEach, describe, it, expect } from "vitest";
import {
  conversationDraftKey,
  usePlazaConversationDrafts,
  plazaLocation,
  selectedConversation,
  isBootstrapMessage,
  normalizePlazaRole,
  retainedTraceTaskIds,
} from "./conversation-state";
import { conversationsSchema, type PlazaConversation } from "./schema";
import { plazaKeys } from "./queries";
const first: PlazaConversation = {
  attempt: 1,
  sessionId: "old",
  taskId: "task",
  state: "failed",
  createdAt: "",
  current: false,
  canSend: false,
  blockedReason: "historical_attempt",
  bootstrapMessageId: "",
  responseOnly: false,
};
beforeEach(() => usePlazaConversationDrafts.getState().reset());
describe("isolated operation drafts", () => {
  it("keeps user/workspace/operation/session drafts separate", () => {
    const one = conversationDraftKey("u", "w", "op1", "s1"),
      two = conversationDraftKey("u", "w", "op2", "s2");
    const state = usePlazaConversationDrafts.getState();
    state.write(one, "original");
    state.write(two, "other");
    expect(usePlazaConversationDrafts.getState().drafts[one]?.content).toBe(
      "original",
    );
    expect(one).not.toBe(conversationDraftKey("another", "w", "op1", "s1"));
    expect(one).not.toBe(conversationDraftKey("u", "w2", "op1", "s1"));
  });
  it("preserves failure retry id and text typed while an earlier send completes", () => {
    const key = conversationDraftKey("u", "w", "op", "s"),
      state = usePlazaConversationDrafts.getState();
    state.write(key, "first");
    const request =
      usePlazaConversationDrafts.getState().drafts[key]!.requestKey;
    state.write(key, "first");
    expect(usePlazaConversationDrafts.getState().drafts[key]!.requestKey).toBe(
      request,
    );
    state.write(key, "second");
    state.acknowledge(key, request);
    expect(usePlazaConversationDrafts.getState().drafts[key]!.content).toBe(
      "second",
    );
    state.acknowledge(
      key,
      usePlazaConversationDrafts.getState().drafts[key]!.requestKey,
    );
    expect(usePlazaConversationDrafts.getState().drafts[key]).toBeUndefined();
  });
});
describe("history, scope and display", () => {
  it("retains failed task traces without assistant rows and excludes visible or queued runs", () => {
    const ids = [1, 2, 3, 4].map((value) => `00000000-0000-4000-8000-${String(value).padStart(12, "0")}`);
    const messages = ids.map((id, i) => ({
      id: `m${i}`,
      chat_session_id: "s",
      role: i === 1 ? "assistant" as const : "user" as const,
      content: "stored content",
      task_id: id!,
      created_at: "",
    }));
    expect(retainedTraceTaskIds(messages, ids[0]!, {
      task_id: ids[2],
      queued_tasks: [{ task_id: ids[3]!, status: "queued", created_at: "" }],
    })).toEqual([ids[0]]);
    expect(retainedTraceTaskIds([], "not-a-task-id", null)).toEqual([]);
  });
  it("restores an explicitly selected historical attempt, otherwise current", () => {
    const current = { ...first, attempt: 2, sessionId: "new", current: true };
    expect(selectedConversation([first, current], "old")).toBe(first);
    expect(selectedConversation([first, current], "missing")).toBe(current);
  });
  it("persists selection in Plaza URL without changing other filters", () => {
    expect(
      plazaLocation(
        "/acme/agents/plaza",
        new URLSearchParams("filter=mine"),
        "op",
        "s",
      ),
    ).toBe("/acme/agents/plaza?filter=mine&operation=op&session=s");
    expect(
      plazaLocation(
        "/acme/agents/plaza",
        new URLSearchParams("operation=old&session=old"),
        "new",
      ),
    ).toBe("/acme/agents/plaza?operation=new");
  });
  it("defaults unknown permissions to read-only and preserves workspace key isolation", () => {
    const parsed = conversationsSchema.parse({
      items: [{ attempt: 1, session_id: "s", state: "future" }],
    }).items[0]!;
    expect(parsed.canSend).toBe(false);
    expect(plazaKeys.operations("u", "a")).not.toEqual(
      plazaKeys.operations("u", "b"),
    );
    expect(plazaKeys.bootstrap("u", "a")).not.toEqual(
      plazaKeys.bootstrap("other", "a"),
    );
  });
  it("collapses only the known bootstrap message without deleting it", () => {
    const message = {
      id: "m",
      chat_session_id: "s",
      role: "user" as const,
      task_id: "task",
      created_at: "",
      content:
        "Perform the user's Seeyon Agent Plaza export operation op on this runtime. platform-provided deterministic worker",
    };
    expect(isBootstrapMessage(message, "op", first)).toBe(true);
    expect(
      isBootstrapMessage(
        { ...message, content: "Explain this error" },
        "op",
        first,
      ),
    ).toBe(false);
  });
  it("maps older engineering roles to the approved three-role taxonomy", () => {
    expect(normalizePlazaRole("frontend")).toBe("development");
    expect(normalizePlazaRole("product")).toBe("product");
    expect(normalizePlazaRole("testing")).toBe("testing");
  });
});
