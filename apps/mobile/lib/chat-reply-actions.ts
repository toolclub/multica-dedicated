import type { ChatMessage, ChatPendingTask, ChatQuickAction } from "@multica/core/types";

/** Ordinary suggestions remain reusable. Mika decisions belong only to the unanswered tail. */
export function chatReplyActions(
  message: ChatMessage,
  latestId: string | undefined,
  pendingTask?: ChatPendingTask | null,
): ChatQuickAction[] {
  const actions = message.quick_actions ?? [];
  if (!actions.some(action => action.decision)) return actions;
  if (
    message.role !== "assistant" || message.id !== latestId ||
    message.failure_reason || message.message_kind === "no_response" ||
    pendingTask === undefined || pendingTask?.task_id || pendingTask?.queued_tasks?.length ||
    actions.length < 2 || actions.length > 3 || !actions.every(action => action.decision === true)
  ) return [];

  // Send the exact displayed reply. A decision never has a hidden instruction.
  const labels = actions.map(action => typeof action.label === "string" ? action.label.trim() : "");
  if (labels.some(label => !label) || new Set(labels).size !== labels.length) return [];
  return labels.map(label => ({ label, prompt: label, decision: true }));
}
