import { create } from "zustand";
import { createSafeId } from "../../utils";
import { registerDraftCleanup } from "../../drafts/cleanup-registry";
import type { ChatMessage, ChatPendingTask } from "../../types";
import { isTaskMessageTaskId } from "../../chat/queries";
import type { PlazaConversation } from "./schema";

export interface ConversationDraft {
  content: string;
  requestKey: string;
}
interface ConversationDrafts {
  drafts: Record<string, ConversationDraft>;
  write: (key: string, content: string) => void;
  acknowledge: (key: string, requestKey: string) => void;
  reset: () => void;
}
export const conversationDraftKey = (
  user: string,
  workspace: string,
  operation: string,
  session: string,
) => JSON.stringify([user, workspace, operation, session]);
// Composer drafts stay in memory and never share the global chat selection.
export const usePlazaConversationDrafts = create<ConversationDrafts>((set) => ({
  drafts: {},
  write: (key, content) =>
    set((state) =>
      state.drafts[key]?.content === content
        ? state
        : {
            drafts: {
              ...state.drafts,
              [key]: { content, requestKey: createSafeId() },
            },
          },
    ),
  acknowledge: (key, requestKey) =>
    set((state) => {
      if (state.drafts[key]?.requestKey !== requestKey) return state;
      const drafts = { ...state.drafts };
      delete drafts[key];
      return { drafts };
    }),
  reset: () => set({ drafts: {} }),
}));
registerDraftCleanup({
  storageKey: "seeyon-plaza-conversation-inputs",
  workspaceScoped: false,
  resetInMemory: () => usePlazaConversationDrafts.getState().reset(),
});

export function selectedConversation(
  items: PlazaConversation[],
  sessionId: string,
): PlazaConversation | undefined {
  return (
    items.find((item) => item.sessionId === sessionId) ||
    items.find((item) => item.current) ||
    items.at(-1)
  );
}
export function isBootstrapMessage(
  message: ChatMessage,
  operationId: string,
  conversation: PlazaConversation,
): boolean {
  if (conversation.bootstrapMessageId)
    return message.id === conversation.bootstrapMessageId;
  return (
    message.role === "user" &&
    message.content.startsWith(`Perform the user's Seeyon Agent Plaza `) &&
    message.content.includes(`operation ${operationId} `) &&
    message.content.includes("platform-provided deterministic worker")
  );
}
export function normalizePlazaRole(
  role: string,
): "product" | "development" | "testing" {
  return role === "product" || role === "testing" ? role : "development";
}

// A failed run can retain task events without a final assistant chat row.
// Keep those events discoverable, without inventing an assistant reply or
// treating a finished execution as the current pending task.
export function retainedTraceTaskIds(
  messages: ChatMessage[],
  latestTaskId: string,
  pending: ChatPendingTask | null | undefined,
): string[] {
  const represented = new Set(
    messages
      .filter((message) => message.role === "assistant")
      .map((message) => message.task_id),
  );
  const inFlight = new Set([
    pending?.task_id,
    ...(pending?.queued_tasks ?? []).map((task) => task.task_id),
  ]);
  return [...new Set([...messages.map((message) => message.task_id), latestTaskId])]
    .filter((id): id is string =>
      isTaskMessageTaskId(id) && !represented.has(id) && !inFlight.has(id),
    );
}
export function plazaLocation(
  pathname: string,
  searchParams: URLSearchParams,
  operationId: string,
  sessionId = "",
): string {
  const params = new URLSearchParams(searchParams);
  if (operationId) params.set("operation", operationId);
  else params.delete("operation");
  if (operationId && sessionId) params.set("session", sessionId);
  else params.delete("session");
  const query = params.toString();
  return `${pathname}${query ? `?${query}` : ""}`;
}
