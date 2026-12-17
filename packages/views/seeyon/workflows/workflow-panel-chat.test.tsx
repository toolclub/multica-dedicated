import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { useState, type ComponentProps } from "react";
import { createChatStore, registerChatStore, useChatStore } from "@multica/core/chat";
import { toast } from "sonner";
import { beforeEach, expect, it, vi } from "vitest";
import { documentSchema } from "@multica/core/seeyon/workflows";
import type { ChatPendingTask } from "@multica/core/types";
import type { ChatInput } from "../../chat/components/chat-input";
import type { ChatWindowMessages } from "../../chat/components/chat-window-messages";
import { renderWithI18n } from "../../test/i18n";
import chat from "../../locales/en/chat.json";
import WorkflowPanelChat from "./workflow-panel-chat";

const scope = { workspace: { workspaceId: "ws" } };
const session = "19f11fa0-1ec1-4110-8524-e24717498c11";
const { api, commit } = vi.hoisted(() => ({
  api: {
    createChatSession: vi.fn(),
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
  ChatInput: ({ onSend, isRunning, allowSubmitWhileRunning, draftKeyOverride }: ComponentProps<typeof ChatInput>) =>
    <button data-draft-key={draftKeyOverride} onClick={() => void onSend("Check inactive departments", ["spec", "report"], commit, [])}>
      {isRunning ? allowSubmitWhileRunning ? "Queue" : "Stop" : "Send"}
    </button>,
}));
vi.mock("../../chat/components/chat-window-messages", async () => {
  const { MikaDecisionCard } = await import("./mika-decision-card");
  return {
    ChatWindowMessages: ({ onQuickAction, quickActionsDisabled }: ComponentProps<typeof ChatWindowMessages>) =>
      <>
      <button disabled={quickActionsDisabled} onClick={() => void onQuickAction({label:"Refine", prompt:"Add a review"})}>Refine</button>
      <MikaDecisionCard actions={["Review", "Rework"].map(label => ({ label, prompt: label, decision: true }))}
        disabled={quickActionsDisabled} onSelect={action => onQuickAction(action, "decision")} />
      </>,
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
  expect(api.sendChatMessage).toHaveBeenCalledWith(session, "Review", undefined, scope, "decision");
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
  expect(api.sendChatMessage).toHaveBeenCalledWith(session, content, ["spec", "report"], scope);
  expect(commit).toHaveBeenCalledTimes(1);
  expect(toast.error).not.toHaveBeenCalled();
});

it("retains the stop-only behavior while older servers are busy", async () => {
  mount(running);
  fireEvent.click(await screen.findByRole("button", { name: "Stop" }));
  expect(api.sendChatMessage).not.toHaveBeenCalled();
  expect(commit).not.toHaveBeenCalled();
});


it("keeps failed first-send text on the new template and retries against the same selected step", async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const template = documentSchema.parse({
    id: "draft", workspace_id: "ws", kind: "template", version: 1, name: "Directory",
    graph: { nodes: [], edges: [] }, created_at: "now", updated_at: "now",
  });
  registerChatStore(createChatStore({ storage: { getItem: () => null, setItem: vi.fn(), removeItem: vi.fn() } }));
  const prepare = vi.fn();
  function TemplateEditor() {
    const [doc, setDoc] = useState<typeof template>();
    return <WorkflowPanelChat document={doc} agentId="mika" target="Directory review" targetKey="node:review"
      template={{ workspaceId:"ws", ensureTemplate: async () => {
        if (!doc) { prepare(); setDoc(template); }
        return template;
      }}}
      active localEdits={false} clearTarget={vi.fn()} />;
  }
  api.requestJSON.mockResolvedValue({ session_id: session });
  api.createChatSession.mockResolvedValue({ id: session, workspace_id:"ws", agent_id:"mika", creator_id:"member", project_id:null });
  api.getPendingChatTask.mockResolvedValue({});
  api.sendChatMessage.mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce(receipt);
  const { unmount } = renderWithI18n(<QueryClientProvider client={client}><TemplateEditor /></QueryClientProvider>);
  try {
    const first = await screen.findByRole("button", {name:"Send"});
    expect(screen.getByText("Design a template with Mika")).toBeVisible();
    expect(prepare).not.toHaveBeenCalled();
    const key = first.dataset.draftKey!;
    useChatStore.getState().setInputDraft(key, "Check inactive departments");
    fireEvent.click(first);
    await waitFor(() => expect(prepare).toHaveBeenCalledTimes(1));
    const next = key.replace("new-template", "draft");
    await waitFor(() => expect(useChatStore.getState().inputDrafts[next]).toBe("Check inactive departments"));
    expect(useChatStore.getState().inputDrafts[key]).toBeUndefined();
    expect(commit).not.toHaveBeenCalled();
    fireEvent.click(await screen.findByRole("button", {name:"Send"}));
    await waitFor(() => expect(commit).toHaveBeenCalledTimes(1));
    expect(api.sendChatMessage).toHaveBeenLastCalledWith(session, "[Directory review · node:review]\nCheck inactive departments", ["spec", "report"], scope);
    expect(prepare).toHaveBeenCalledTimes(1);
    expect(api.createChatSession).toHaveBeenCalledWith(expect.objectContaining({ workflow_panel_reference_id: "draft" }), scope.workspace);
    useChatStore.getState().clearInputDraft(next);
  } finally { unmount(); client.clear(); }
});

it("shows the published revision and preserves the selected edge in template suggestions", async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const graph = { nodes: [], edges: [] };
  const doc = documentSchema.parse({
    id: "tmpl", workspace_id: "ws", kind: "template", version: 5, name: "Review", graph,
    published: true, active_revision: 2, active_graph: graph, created_at: "now", updated_at: "now",
  });
  api.requestJSON.mockResolvedValue({ session_id: session });
  api.getPendingChatTask.mockResolvedValue({});
  api.sendChatMessage.mockResolvedValue(receipt);
  renderWithI18n(<QueryClientProvider client={client}>
    <WorkflowPanelChat document={doc} agentId="mika" target="A → B" targetKey="edge:e"
      template={{ workspaceId: "ws", ensureTemplate: async () => doc }}
      active localEdits={false} clearTarget={vi.fn()} />
  </QueryClientProvider>);
  expect(await screen.findByText("Published · v2")).toBeVisible();
  fireEvent.click(await screen.findByRole("button", { name: "Refine" }));
  await waitFor(() => expect(api.sendChatMessage).toHaveBeenCalledWith(session, "[A → B · edge:e]\nAdd a review", undefined, scope));
});
