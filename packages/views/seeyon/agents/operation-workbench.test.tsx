import {
  fireEvent,
  render,
  screen,
  waitFor,
  cleanup,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, it, expect, vi } from "vitest";
import translations from "../../locales/en/agents.json";
const mocks = vi.hoisted(() => ({
  messages: vi.fn(),
  pending: vi.fn(),
  taskMessages: vi.fn(),
}));
vi.mock("@multica/core/api", () => ({
  api: {
    listChatMessagesPage: mocks.messages,
    getPendingChatTask: mocks.pending,
    listTaskMessages: mocks.taskMessages,
  },
}));
vi.mock("../../i18n", () => ({
  useT: () => ({
    t: (
      selector: (value: typeof translations) => string,
      vars?: Record<string, unknown>,
    ) => {
      let text = selector(translations);
      for (const [key, value] of Object.entries(vars ?? {}))
        text = text.replaceAll(`{{${key}}}`, String(value));
      return text;
    },
  }),
}));
vi.mock("./run-memory-context", () => ({ RunMemoryContext: ({ taskId }: { taskId: string }) => <div data-testid="memory-run" data-task={taskId} /> }));
vi.mock("../../chat/components/chat-message-list", () => ({
  ChatMessageList: ({
    messages,
    pendingTask,
  }: {
    messages: { id: string; content: string }[];
    pendingTask?: { task_id?: string };
  }) => (
    <div data-testid="transcript">
      {messages.map((message) => (
        <p key={message.id}>{message.content}</p>
      ))}
      {pendingTask?.task_id && <span>Live task: {pendingTask.task_id}</span>}
    </div>
  ),
  ChatMessageSkeleton: () => <p>Transcript loading</p>,
}));
import { OperationWorkbench } from "./operation-workbench";
import {
  plazaApi,
  usePlazaConversationDrafts,
  type PlazaOperation,
  type PlazaConversation,
} from "@multica/core/seeyon/agents";
const taskId = "00000000-0000-4000-8000-000000000001";
const op: PlazaOperation = {
  id: "op-a",
  ownerId: "u",
  workspaceId: "w",
  kind: "export",
  state: "running",
  selection: {
    name: "Export A",
    localRoot: "/a",
    runtimeId: "r",
    sourceAgentId: "a",
    productLine: "v8",
    installMode: "existing",
  },
  sessionId: "s-a",
  taskId,
  releaseId: "",
  agentId: "",
  errorCode: "",
  missingRepositories: [],
  workspaceConflicts: [],
  draft: null,
  snapshot: null,
  composeVersion: "",
  stage: "prepare",
  createdAt: "",
  updatedAt: "",
};
const convo: PlazaConversation = {
  attempt: 1,
  sessionId: "s-a",
  taskId,
  state: "running",
  createdAt: "",
  current: true,
  canSend: true,
  blockedReason: "",
  bootstrapMessageId: "",
  responseOnly: false,
};
let client: QueryClient;
beforeEach(() => {
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  usePlazaConversationDrafts.getState().reset();
  mocks.messages.mockImplementation(async (session: string) => ({
    messages: [
      {
        id: `msg-${session}`,
        chat_session_id: session,
        role: "assistant",
        content: `Reply ${session}`,
        task_id: null,
        created_at: "",
      },
    ],
    limit: 50,
    has_more: false,
  }));
  mocks.pending.mockResolvedValue({
    task_id: taskId,
    status: "running",
    queued_tasks: [],
  });
  mocks.taskMessages.mockResolvedValue([]);
  vi.spyOn(plazaApi, "conversations").mockResolvedValue({ items: [convo] });
});
afterEach(() => {
  cleanup();
  client.clear();
  vi.restoreAllMocks();
});
function view(operation = op, session = "") {
  return (
    <QueryClientProvider client={client}>
      <OperationWorkbench
        operation={operation}
        operations={[
          op,
          { ...op, id: "op-b", selection: { ...op.selection, name: "B" } },
        ]}
        userId="u"
        selectedSessionId={session}
        onOperation={vi.fn()}
        onSession={vi.fn()}
      />
    </QueryClientProvider>
  );
}

describe("embedded execution conversation", () => {
  it("reopens a failed run's saved tool steps when no assistant message was persisted", async () => {
    mocks.messages.mockResolvedValue({
      messages: [
        {
          id: "kickoff",
          chat_session_id: "s-a",
          role: "user",
          content: `Perform the user's Seeyon Agent Plaza export operation op-a on this runtime. platform-provided deterministic worker`,
          task_id: taskId,
          created_at: "",
        },
      ],
      limit: 50,
      has_more: false,
    });
    mocks.pending.mockResolvedValue({});
    mocks.taskMessages.mockResolvedValue([
      {
        task_id: taskId,
        issue_id: "",
        seq: 1,
        type: "error",
        content: "workspace snapshot not found",
      },
    ]);
    vi.mocked(plazaApi.conversations).mockResolvedValue({
      items: [{ ...convo, state: "failed", responseOnly: true }],
    });
    const page = render(view({ ...op, state: "failed" }));
    await screen.findByText("Retained execution steps");
    expect(screen.getByTestId("memory-run")).toHaveAttribute("data-task", taskId);
    expect(
      screen.getByText("workspace snapshot not found"),
    ).toBeInTheDocument();
    page.unmount();
    client.clear();
    render(view({ ...op, state: "failed" }));
    await screen.findByText("Retained execution steps");
    expect(screen.getByRole("button", { name: "Send" })).toBeDisabled();
    fireEvent.change(screen.getByLabelText("Message for this operation"), {
      target: { value: "Explain the failure" },
    });
    expect(screen.getByRole("button", { name: "Send" })).toBeEnabled();
  });
  it("redacts retained tool arguments before summaries are shortened", async () => {
    const secret = "glpat-" + "testfixture".repeat(12);
    mocks.messages.mockResolvedValue({
      messages: [],
      limit: 50,
      has_more: false,
    });
    mocks.pending.mockResolvedValue({});
    mocks.taskMessages.mockResolvedValue([
      {
        task_id: taskId,
        issue_id: "",
        seq: 1,
        type: "tool_use",
        tool: "Bash",
        input: {
          command: `curl --header 'PRIVATE-TOKEN: ${secret}' https://gitlab.example.test`,
        },
      },
    ]);
    render(view({ ...op, state: "failed" }));
    await screen.findByText("Retained execution steps");
    expect(document.body.textContent).not.toContain("glpat-");
    expect(document.body.textContent).not.toContain("testfixture");
    expect(document.body.textContent).toContain("[REDACTED");
  });
  it("restores the server queue indicator after reopening without a local send result", async () => {
    mocks.pending.mockResolvedValue({
      task_id: taskId,
      status: "running",
      queued_tasks: [{ task_id: "queued", status: "queued", created_at: "" }],
    });
    render(view());
    expect(
      await screen.findByText("1 follow-up message(s) waiting to run."),
    ).toBeInTheDocument();
  });
  it("renders live task and messages while sending a queued follow-up", async () => {
    const send = vi.spyOn(plazaApi, "sendConversation").mockResolvedValue({
      messageId: "sent",
      taskId: "next",
      sessionId: "s-a",
      attempt: 1,
      createdAt: "",
      queued: true,
      supportsQueue: true,
      responseOnly: false,
    });
    render(view());
    expect(await screen.findByText("Reply s-a")).toBeInTheDocument();
    expect(screen.getByText(`Live task: ${taskId}`)).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Message for this operation"), {
      target: { value: "Check the setup result" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(send).toHaveBeenCalled());
    expect(send.mock.calls[0]?.slice(0, 4)).toEqual([
      "w",
      "op-a",
      "s-a",
      "Check the setup result",
    ]);
    await waitFor(() =>
      expect(screen.getByLabelText("Message for this operation")).toHaveValue(
        "",
      ),
    );
  });
  it("preserves failed input and reuses its request key on retry", async () => {
    const send = vi
      .spyOn(plazaApi, "sendConversation")
      .mockRejectedValue(new Error("runtime_offline"));
    render(view());
    await screen.findByText("Reply s-a");
    fireEvent.change(screen.getByLabelText("Message for this operation"), {
      target: { value: "Please explain" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await screen.findByRole("alert");
    expect(screen.getByLabelText("Message for this operation")).toHaveValue(
      "Please explain",
    );
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2));
    expect(send.mock.calls[0]?.[4]).toBe(send.mock.calls[1]?.[4]);
  });
  it("keeps drafts and late send completion isolated across operations", async () => {
    vi.mocked(plazaApi.conversations).mockImplementation(async (_ws, id) => ({
      items: [{ ...convo, sessionId: id === "op-a" ? "s-a" : "s-b" }],
    }));
    let finish!: (value: {
      messageId: string;
      taskId: string;
      sessionId: string;
      attempt: number;
      createdAt: string;
      queued: boolean;
      supportsQueue: boolean;
      responseOnly: boolean;
    }) => void;
    vi.spyOn(plazaApi, "sendConversation").mockImplementation(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    );
    const page = render(view());
    await screen.findByText("Reply s-a");
    fireEvent.change(screen.getByLabelText("Message for this operation"), {
      target: { value: "For A" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(plazaApi.sendConversation).toHaveBeenCalled());
    page.rerender(view({ ...op, id: "op-b", sessionId: "s-b" }));
    await screen.findByText("Reply s-b");
    expect(screen.getByLabelText("Message for this operation")).toHaveValue("");
    fireEvent.change(screen.getByLabelText("Message for this operation"), {
      target: { value: "For B" },
    });
    finish({
      messageId: "sent-a",
      taskId: "next",
      sessionId: "s-a",
      attempt: 1,
      createdAt: "",
      queued: false,
      supportsQueue: true,
      responseOnly: false,
    });
    await waitFor(() =>
      expect(screen.getByLabelText("Message for this operation")).toHaveValue(
        "For B",
      ),
    );
    expect(screen.queryByText("For A")).not.toBeInTheDocument();
  });
  it("shows old retry history read-only and keeps failed current attempt available for diagnostics", async () => {
    vi.mocked(plazaApi.conversations).mockResolvedValue({
      items: [
        { ...convo, current: false, canSend: false },
        {
          ...convo,
          attempt: 2,
          sessionId: "s-new",
          state: "failed",
          responseOnly: true,
        },
      ],
    });
    const page = render(view({ ...op, state: "failed" }, "s-a"));
    await screen.findByText("Reply s-a");
    expect(screen.getByRole("button", { name: "Send" })).toBeDisabled();
    page.rerender(view({ ...op, state: "failed" }, "s-new"));
    await screen.findByText("Reply s-new");
    expect(
      screen.getByText(translations.plaza.workbench.response_only),
    ).toBeInTheDocument();
    expect(
      screen.getByLabelText("Message for this operation"),
    ).not.toHaveAttribute("readonly");
  });
  it("collapses the bootstrap instruction but retains its exact text", async () => {
    const kickoff =
      "Perform the user's Seeyon Agent Plaza export operation op-a on this runtime. platform-provided deterministic worker";
    mocks.messages.mockResolvedValue({
      messages: [
        {
          id: "boot",
          chat_session_id: "s-a",
          role: "user",
          content: kickoff,
          task_id: taskId,
          created_at: "",
        },
      ],
      limit: 50,
      has_more: false,
    });
    render(view());
    const summary = await screen.findByText(
      "Assembly instructions · expand original",
    );
    expect(summary.closest("details")).not.toHaveAttribute("open");
    expect(screen.getByText(kickoff)).toBeInTheDocument();
    expect(screen.getByTestId("transcript")).not.toHaveTextContent(kickoff);
  });
});
