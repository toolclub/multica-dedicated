import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import type { ComponentProps } from "react";
import { toast } from "sonner";
import { beforeEach, expect, it, vi } from "vitest";
import { documentSchema } from "@multica/core/seeyon/workflows";
import type { ChatPendingTask } from "@multica/core/types";
import type { ChatInput } from "../../chat/components/chat-input";
import type { ChatWindowMessages } from "../../chat/components/chat-window-messages";
import { renderWithI18n } from "../../test/i18n";
import chat from "../../locales/en/chat.json";
import WorkflowPanelChat from "./workflow-panel-chat";

const session = "19f11fa0-1ec1-4110-8524-e24717498c11";
const { api, commit } = vi.hoisted(() => ({
  api: {
    requestJSON: vi.fn(), getPendingChatTask: vi.fn(), sendChatMessage: vi.fn(),
    listChatSessions: async () => [],
  },
  commit: vi.fn(),
}));
vi.mock("@multica/core/api", async () => ({ ...await vi.importActual("@multica/core/api"), api }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/auth", () => {
  const getState = () => ({ user: { id: "member" } });
  return { useAuthStore: Object.assign((select: (state: unknown) => unknown) => select(getState()), { getState }) };
});
vi.mock("sonner", () => ({ toast: { info: vi.fn(), error: vi.fn() } }));
vi.mock("../../chat/components/use-chat-draft-restore", () => ({ useChatDraftRestore: () => ({}) }));
vi.mock("../../chat/components/chat-input", () => ({
  ChatInput: ({ onSend, isRunning, allowSubmitWhileRunning }: ComponentProps<typeof ChatInput>) =>
    <button onClick={() => void onSend("Check inactive departments", ["spec", "report"], commit, [])}>
      {isRunning ? allowSubmitWhileRunning ? "Queue" : "Stop" : "Send"}
    </button>,
}));
vi.mock("../../chat/components/chat-window-messages", async () => {
  const { MikaDecisionCard } = await import("./mika-decision-card");
  return {
    ChatWindowMessages: ({ onQuickAction, quickActionsDisabled }: ComponentProps<typeof ChatWindowMessages>) =>
      <MikaDecisionCard actions={["Review", "Rework"].map(label => ({ label, prompt: label, decision: true }))}
        disabled={quickActionsDisabled} onSelect={action => onQuickAction(action, "decision")} />,
  };
});

const receipt = { message_id: "message", task_id: "follow-up", created_at: "2026-12-15T10:00:00Z" };
const running = { task_id: "head", status: "running" };
function mount(task: ChatPendingTask = {}) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  api.requestJSON.mockResolvedValue({ session_id: session });
  api.getPendingChatTask.mockResolvedValue(task);
  const document = documentSchema.parse({
    id: "doc", workspace_id: "ws", issue_id: "parent", kind: "reference", version: 2, name: "Address book",
    graph: { nodes: [], edges: [] }, active_revision: 2, created_at: "now", updated_at: "now",
  });
  renderWithI18n(<QueryClientProvider client={client}>
    <WorkflowPanelChat document={document} agentId="mika" target="Review" targetKey="node:r"
      active localEdits={false} clearTarget={vi.fn()} />
  </QueryClientProvider>);
}
beforeEach(() => { vi.clearAllMocks(); });

it("reports an already resolved decision without claiming a new turn or leaving the choice busy", async () => {
  api.sendChatMessage.mockResolvedValue({ decision_resolved: true });
  mount();
  const choice = await screen.findByRole("button", { name: "Review" });
  fireEvent.click(choice);
  await waitFor(() => expect(toast.info).toHaveBeenCalledWith(chat.message_list.decision_resolved));
  expect(api.sendChatMessage).toHaveBeenCalledWith(session, "Review", undefined, undefined, "decision");
  await waitFor(() => expect(choice).toBeEnabled());
  expect(commit).not.toHaveBeenCalled();
});

it("warns about an unbound file while clearing the accepted message exactly once", async () => {
  api.sendChatMessage.mockResolvedValue({ ...receipt, attachment_ids: ["report"] });
  mount();
  fireEvent.click(await screen.findByRole("button", { name: "Send" }));
  await waitFor(() => expect(commit).toHaveBeenCalledTimes(1));
  expect(toast.error).toHaveBeenCalledWith(chat.input.attachment_bind_failed_toast);
  expect(api.sendChatMessage).toHaveBeenCalledTimes(1);
});

it("retains failed input and accepts an older send receipt on retry without a false attachment warning", async () => {
  api.sendChatMessage.mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce(receipt);
  mount();
  fireEvent.click(await screen.findByRole("button", { name: "Send" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Could not send");
  expect(commit).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "Send" }));
  await waitFor(() => expect(commit).toHaveBeenCalledTimes(1));
  expect(toast.error).not.toHaveBeenCalled();
});

it("keeps the selected step on a queued follow-up and shows the server queue", async () => {
  const task = { ...running, supports_queue: true };
  mount(task);
  const send = await screen.findByRole("button", { name: "Queue" });
  const content = "[Review]\nCheck inactive departments";
  api.sendChatMessage.mockResolvedValue({ ...receipt, queued: true, attachment_ids: ["report", "spec"] });
  api.getPendingChatTask.mockResolvedValue({ ...task, queued_tasks: [{ ...receipt, status: "queued", content }] });
  fireEvent.click(send);
  expect(await screen.findByRole("region", { name: "1 queued message" })).toHaveTextContent("Check inactive departments");
  expect(api.sendChatMessage).toHaveBeenCalledWith(session, content, ["spec", "report"]);
  expect(commit).toHaveBeenCalledTimes(1);
  expect(toast.error).not.toHaveBeenCalled();
});

it("retains the stop-only behavior while older servers are busy", async () => {
  mount(running);
  fireEvent.click(await screen.findByRole("button", { name: "Stop" }));
  expect(api.sendChatMessage).not.toHaveBeenCalled();
  expect(commit).not.toHaveBeenCalled();
});
