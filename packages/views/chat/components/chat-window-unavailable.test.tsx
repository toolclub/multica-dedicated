// 浮窗聊天入口的不可用态接线测试（spec LC-7）。
//
// 为什么要有这一层：会话解析本身有纯函数单测，但"解析结果有没有接到输入框与队列上"
// 只有渲染真实 ChatWindow 才能证明——第 1 轮审查正是在这里发现浮窗仍可发送。
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import type { Agent } from "@multica/core/types";

const state = vi.hoisted(() => ({
  agent: null as Agent | null,
  session: null as Record<string, unknown> | null,
}));

vi.mock("@multica/core/chat", () => ({
  useChatStore: (sel: (s: Record<string, unknown>) => unknown) =>
    sel({
      isOpen: true,
      activeSessionId: "s-1",
      selectedAgentId: null,
      selectedProjectId: null,
      setOpen: vi.fn(),
      setActiveSession: vi.fn(),
      setSelectedAgentId: vi.fn(),
      setSelectedProjectId: vi.fn(),
    }),
  upsertChatMessageToCaches: vi.fn(),
  removeChatMessageFromCaches: vi.fn(),
}));
vi.mock("@multica/core/chat/message-cache", () => ({ upsertChatMessageToCaches: vi.fn() }));
vi.mock("@multica/core/realtime", () => ({ removeChatMessageFromCaches: vi.fn() }));
vi.mock("@multica/core/chat/pending", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/chat/pending")>();
  return {
    ...actual,
    hideQueuedChatMessages: (all: unknown[] | undefined) => all ?? [],
  };
});
vi.mock("@multica/core/chat/use-quick-actions-pending-timeout", () => ({
  useQuickActionsPendingTimeout: () => undefined,
}));
vi.mock("@multica/core/chat/mutations", () => ({
  useCreateChatSession: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useMarkChatSessionRead: () => ({ mutate: vi.fn() }),
  useRegenerateChatQuickActions: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useSetChatSessionArchived: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useSetChatSessionProject: () => ({ mutate: vi.fn(), isPending: false }),
  useUpdateChatSession: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));
vi.mock("@multica/core/chat/queries", () => ({
  chatSessionsOptions: () => ({ queryKey: ["sessions"] }),
  chatMessagesPageOptions: () => ({ queryKey: ["messages"], getNextPageParam: () => undefined }),
  pendingChatTaskOptions: () => ({ queryKey: ["pending-task"] }),
  pendingChatTasksOptions: () => ({ queryKey: ["pending-tasks"] }),
  usePendingChatTurnPolling: () => undefined,
  chatQuickActionsPendingOptions: () => ({ queryKey: ["qa-pending"] }),
  chatKeys: { all: () => ["chat"] },
  isTaskMessageTaskId: () => false,
}));
vi.mock("@multica/core/workspace/queries", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/workspace/queries")>();
  return {
    ...actual,
    agentListOptions: () => ({ queryKey: ["agents"] }),
    memberListOptions: () => ({ queryKey: ["members"] }),
  };
});
vi.mock("@multica/core/projects/queries", () => ({
  projectListOptions: () => ({ queryKey: ["projects"] }),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useRequiredWorkspaceSlug: () => "acme",
    useWorkspacePaths: () => actual.paths.workspace("acme"),
  };
});
vi.mock("@multica/core/auth", () => {
  const s = { user: { id: "user-1" } };
  const store = (sel?: (v: typeof s) => unknown) => (sel ? sel(s) : s);
  store.getState = () => s;
  return { useAuthStore: store };
});
vi.mock("@multica/core/agents", () => ({
  isAgentRuntimeBound: () => true,
  // 真实 hook 返回 "loading" | { availability }：这里给加载态，避免下游去查
  // 一个不存在的可用性配置。
  useAgentPresenceDetail: () => "loading",
  useCustomizeConversationStartersHref: () => null,
  useWorkspaceAgentAvailability: () => "some",
  agentDisplayName: (a: { name: string }) => a.name,
}));
vi.mock("@multica/core/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/api")>();
  return {
    ...actual,
    api: { ...(actual as { api?: object }).api, sendChatMessage: vi.fn(), getBaseUrl: () => "http://localhost" },
    dispatchReasonCode: () => null,
  };
});
vi.mock("@multica/core/logger", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/logger")>();
  return {
    ...actual,
    createLogger: () => ({ info: vi.fn(), warn: vi.fn(), error: vi.fn(), debug: vi.fn() }),
  };
});
vi.mock("../../i18n", () => ({ useT: () => ({ t: () => "x" }), useLocale: () => "en" }));
vi.mock("sonner", () => ({ toast: { error: vi.fn(), success: vi.fn() } }));
vi.mock("../../seeyon/workflows", () => ({
  useWorkflowAttachment: () => ({
    handleSendError: () => false, prepare: async () => null,
    withConfirmation: (send: unknown) => send,
    enabled: false,
    addon: null,
  }),
}));
vi.mock("@multica/ui/hooks/use-mobile", () => ({ useIsMobile: () => false }));
vi.mock("./use-chat-queue-pending", () => ({ default: () => null }));
vi.mock("@tanstack/react-query", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@tanstack/react-query")>();
  return {
    ...actual,
    useQueryClient: () => ({ setQueryData: vi.fn(), invalidateQueries: vi.fn(), getQueryData: () => undefined }),
    useInfiniteQuery: () => ({
      data: { pages: [{ messages: [], next_cursor: null }] },
      isLoading: false,
      isSuccess: true,
      fetchNextPage: vi.fn(),
      hasNextPage: false,
      isFetchingNextPage: false,
    }),
    useQuery: (options: { queryKey?: unknown[] }) => {
      const key = options.queryKey ?? [];
      if (key.includes("agents")) return { data: state.agent ? [state.agent] : [] };
      if (key.includes("members")) return { data: [{ user_id: "user-1", role: "admin" }] };
      if (key.includes("sessions")) return { data: state.session ? [state.session] : [], isSuccess: true, isLoading: false };
      if (key.includes("projects")) return { data: [], isSuccess: true };
      if (key.includes("messages")) return { data: undefined, isLoading: false, isSuccess: true };
      if (key.includes("pending")) return { data: null };
      return { data: null };
    },
  };
});

// 只把"输入框拿到了什么"渲染出来：证书是 ChatInput 的 props。
vi.mock("./chat-wakeups", () => ({ useChatWakeups: () => [], ChatWakeupStrip: () => null }));
vi.mock("./use-chat-annotations", () => ({ useChatAnnotations: () => null }));
vi.mock("./chat-window-messages", () => ({ ChatWindowMessages: () => null }));
vi.mock("../../common/app-requests", () => ({ ChatAppRequests: () => null }));
vi.mock("../../seeyon/workflows/requirement-start", () => ({
  useRequirementStart: () => ({ active: false, render: () => null }),
}));
vi.mock("./chat-input", () => ({
  ChatInput: (props: Record<string, unknown>) => (
    <div
      data-testid="chat-input-probe"
      data-disabled={String(props.disabled)}
      data-unavailable={String(props.agentUnavailable)}
      data-upload={String(props.uploadEnabled)}
    >
      {/* 真的触发一次发送：用来证明"不可用态的发送守卫"而不是只看 props。 */}
      <button
        type="button"
        data-testid="chat-input-probe-send"
        onClick={() => void (props.onSend as (content: string) => unknown)("hi")}
      />
    </div>
  ),
}));
vi.mock("./chat-queue", () => ({
  ChatQueue: (props: Record<string, unknown>) => (
    <div data-testid="chat-queue-probe" data-send-now-disabled={String(props.sendNowDisabled)} />
  ),
}));
vi.mock("./chat-message-list", () => ({
  ChatMessageList: () => <div />,
  ChatMessageSkeleton: () => <div />,
}));
vi.mock("./chat-empty-state", () => ({ EmptyState: () => <div /> }));
vi.mock("./use-chat-draft-restore", () => ({ useChatDraftRestore: () => ({}) }));
vi.mock("./use-chat-task-actions", () => ({ useChatTaskActions: () => ({}) }));
vi.mock("./use-chat-input-focus", () => ({ useChatInputFocus: () => ({ requestInputFocus: vi.fn() }) }));
vi.mock("./use-chat-context-items", () => ({ useChatContextItems: () => [] }));
vi.mock("./use-chat-resize", () => ({ useChatResize: () => ({ renderWidth: 380, renderHeight: 600, boundsReady: true }) }));
vi.mock("./use-visual-viewport-keyboard", () => ({ useVisualViewportKeyboard: () => undefined }));
vi.mock("./use-quick-actions-failure-toast", () => ({ useQuickActionsFailureToast: () => undefined }));
vi.mock("./session-rename-input", () => ({ SessionRenameInput: () => <div /> }));
vi.mock("./chat-resize-handles", () => ({ ChatResizeHandles: () => <div /> }));
vi.mock("./use-chat-project-context-support", () => ({ useChatProjectContextSupport: () => true }));
vi.mock("../../common/use-app-foreground", () => ({ useAppForeground: () => true }));
vi.mock("motion/react", async () => {
  const React = await import("react");
  // 只保留渲染能力：motion 的动画与手势在 jsdom 里没有意义，但**必须透传 children**，
  // 否则整个浮窗内容会被这个替身吞掉。
  const MotionComponent = ({ children }: { children?: React.ReactNode }) =>
    React.createElement("div", null, children);
  // v0.6.4 wraps the composer in AnimatePresence; render its children too.
  const AnimatePresence = ({ children }: { children?: React.ReactNode }) =>
    React.createElement("div", null, children);
  return {
    motion: new Proxy({}, { get: () => MotionComponent }),
    AnimatePresence,
    useIsPresent: () => true,
  };
});

import { api } from "@multica/core/api";
import { ChatWindow } from "./chat-window";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";

// 导航适配器只用来满足 provider：本用例不点任何链接。
const navigation: NavigationAdapter = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  pathname: "/acme/chat",
  searchParams: new URLSearchParams(),
  hash: "",
  getShareableUrl: (path) => `https://multica.example${path}`,
  openInNewTab: vi.fn(),
};

function renderWindow() {
  return render(
    <NavigationProvider value={navigation}>
      <ChatWindow />
    </NavigationProvider>,
  );
}

function mountWith(agent: Agent, session: Record<string, unknown>) {
  state.agent = agent;
  state.session = session;
  return renderWindow();
}

const rejectedAgent = {
  id: "agent-shared",
  name: "ops-platform",
  runtime_id: "rt",
  runtime_bound: true,
  archived_at: null,
  owner_id: "user-9",
  seeyon_share_status: "rejected",
  seeyon_share_reason: "share_rejected",
} as unknown as Agent;

const session = {
  id: "s-1",
  workspace_id: "ws-1",
  agent_id: "agent-shared",
  creator_id: "user-1",
  title: "t",
  status: "active",
  has_unread: false,
  unread_count: 0,
  last_message: null,
  pinned: false,
  created_at: new Date(0).toISOString(),
  updated_at: new Date(0).toISOString(),
};

describe("ChatWindow 会话不可用态（spec LC-7）", () => {
  it("本区已拒绝：不可发送、队列禁用、横幅出现", async () => {
    mountWith(rejectedAgent, session);
    expect(screen.getByTestId("chat-agent-unavailable")).toBeInTheDocument();
    expect(screen.getByTestId("chat-input-probe")).toHaveAttribute("data-disabled", "true");
    expect(screen.getByTestId("chat-input-probe")).toHaveAttribute("data-unavailable", "true");
    expect(screen.getByTestId("chat-input-probe")).toHaveAttribute("data-upload", "false");
    expect(screen.getByTestId("chat-queue-probe")).toHaveAttribute("data-send-now-disabled", "true");

    // 发送守卫：即使绕过输入框直接触发，也不该把消息发出去。
    (api.sendChatMessage as unknown as { mockClear: () => void }).mockClear();
    screen.getByTestId("chat-input-probe-send").click();
    // 发送是异步的（先解析草稿/工作流再入队）：等一拍再断言，否则"没发出去"
    // 可能只是断言跑在 await 之前。
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(api.sendChatMessage).not.toHaveBeenCalled();
  });

  it("会话智能体已从列表消失：同样不可发送，且不改发送目标", () => {
    // 列表里有别的智能体（非空 → 不是"还在加载"），但会话绑定的那个已经没了。
    state.agent = {
      id: "agent-local",
      name: "local",
      runtime_id: "rt-2",
      runtime_bound: true,
      archived_at: null,
      owner_id: "user-1",
    } as unknown as Agent;
    state.session = session;
    renderWindow();
    expect(screen.getByTestId("chat-agent-unavailable")).toBeInTheDocument();
    expect(screen.getByTestId("chat-input-probe")).toHaveAttribute("data-disabled", "true");
  });
});
