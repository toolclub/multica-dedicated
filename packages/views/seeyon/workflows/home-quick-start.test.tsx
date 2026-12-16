import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  act,
  fireEvent,
  screen,
  within,
  waitFor,
} from "@testing-library/react";
import type { ComponentProps } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";
import {
  documentSchema,
  workflowTemplatesOptions,
} from "@multica/core/seeyon/workflows";
import { HomeQuickStart } from "./requirement-start";
import { RequirementChatTarget } from "./requirement-mika";

const st = vi.hoisted(() => ({ request: vi.fn(), agents: vi.fn(), members: vi.fn(), newIssue: vi.fn() }));
vi.mock("@multica/core/api", async () => ({
  ...(await vi.importActual("@multica/core/api")),
  api: { requestJSON: st.request, listAgents: st.agents, listMembers: st.members },
}));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "w", slug: "v8" }),
  useWorkspacePaths: () => ({ chat: () => "/v8/chat", runtimes: () => "/v8/runtimes", agentDetail: (id: string) => "/v8/agents/" + id }),
}));
vi.mock("@multica/core/auth", async () => ({
  ...(await vi.importActual("@multica/core/auth")),
  useAuthStore: (select: (state: {user: {id: string}}) => unknown) => select({user: {id: "member"}}),
}));
vi.mock("@multica/core/modals", () => ({
  useModalStore: {getState: () => ({open: st.newIssue})},
}));
vi.mock("../../navigation", () => ({
  AppLink: (props: ComponentProps<"a">) => <a {...props} />,
}));

const first = {
  id: "design",
  title: "范围设计",
  description: "scope",
  position: { x: 0, y: 0 },
  assignee: null,
};
const human = {
  ...first,
  id: "qa",
  title: "业务验收",
  requires_confirmation: true,
  deliverable: "授权范围测试结果",
};
const graph = {
  nodes: [first, human],
  edges: [{ id: "d", source: "design", target: "qa", kind: "dependency" }],
};
const template = {
  id: "tpl",
  workspace_id: "w",
  kind: "template",
  name: "Unpublished draft",
  version: 4,
  active_revision: 2,
  active_name: "通讯录研发",
  active_graph: graph,
  graph,
  created_at: "now",
  updated_at: "now",
  published: true,
};
function mount(locale: "en" | "zh-Hans" = "en", direct = false) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  renderWithI18n(
    <QueryClientProvider client={client}>
      {direct ? <RequirementChatTarget wsId="w">Ready to start</RequirementChatTarget> : <HomeQuickStart />}
    </QueryClientProvider>,
    { locale },
  );
  return client;
}
const mika = {
  id: "mika", system_key: "mika", owner_id: "other", runtime_id: "r1",
  permission_mode: "public_to", invocation_targets: [{target_type: "workspace"}],
  runtime_availability: "offline",
};
beforeEach(() => {
  vi.clearAllMocks();
  st.agents.mockResolvedValue([mika]);
  st.members.mockResolvedValue([{user_id: "member", role: "member"}]);
  st.request.mockImplementation(async (path: string) =>
    path.endsWith("/config")
      ? { enabled: true }
      : [
          template,
          { ...template, id: "draft", name: "Private draft", published: false },
        ],
  );
});

it("exposes Chinese quick start in the workspace page and pins only a published template", async () => {
  mount("zh-Hans");
  fireEvent.click(await screen.findByRole("button", { name: "快速开始" }));
  const guide = within(screen.getByRole("dialog", { name: "快速开始" }));
  await guide.findByRole("option", { name: "通讯录研发 · v2" });
  expect(guide.queryByRole("option", { name: "Private draft" })).toBeNull();
  expect(guide.getByText("首批步骤").nextElementSibling).toHaveTextContent(
    "范围设计",
  );
  expect(guide.getByText("人工确认点").nextElementSibling).toHaveTextContent(
    "业务验收",
  );
  expect(guide.getByRole("link", { name: "继续到 Mika" })).toHaveAttribute(
    "href",
    "/v8/chat?quickStart=requirement&template=tpl&revision=2",
  );
  expect(guide.queryByRole("link", { name: "工作流管理" })).toBeNull();
  fireEvent.click(guide.getByRole("radio", { name: "从空白方案开始" }));
  expect(guide.getByRole("link", { name: "继续到 Mika" })).toHaveAttribute(
    "href",
    "/v8/chat?quickStart=requirement",
  );
});

it("does not request workflow config while resolving a guest workspace", async () => {
  st.members.mockResolvedValue([{ user_id: "member", role: "guest" }]);
  const client = mount();
  await waitFor(() => expect(client.isFetching()).toBe(0));
  expect(st.members).toHaveBeenCalled();
  expect(st.request).not.toHaveBeenCalled();
  expect(screen.queryByRole("button", { name: "Quick start" })).toBeNull();
});

it("opens the manual issue form directly without creating a workflow", async () => {
  mount();
  fireEvent.click(await screen.findByRole("button", { name: "Quick start" }));
  fireEvent.click(screen.getByRole("button", { name: "Create issue" }));
  expect(st.newIssue).toHaveBeenCalledWith("create-issue");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(st.request.mock.calls.every(([, init]) => init.method === "GET")).toBe(
    true,
  );
});

it("keeps blank and single starts available when the template catalogue is empty", async () => {
  st.request.mockImplementation(async (path: string) =>
    path.endsWith("/config") ? { enabled: true } : [],
  );
  mount();
  fireEvent.click(await screen.findByRole("button", { name: "Quick start" }));
  await waitFor(() => expect(screen.getByRole("radio", {name: "Blank workflow"})).toBeChecked());
  expect(screen.queryByRole("radio", {name: "Published template"})).toBeNull();
  expect(
    screen.getByRole("link", { name: "Continue with Mika" }),
  ).toHaveAttribute("href", "/v8/chat?quickStart=requirement");
});

it("keeps the inspected release until a member selects another version", async () => {
  const cache = mount();
  fireEvent.click(await screen.findByRole("button", { name: "Quick start" }));
  const guide = within(screen.getByRole("dialog", { name: "Quick start" }));
  await guide.findByRole("option", { name: "通讯录研发 · v2" });
  act(() =>
    cache.setQueryData(workflowTemplatesOptions("w").queryKey, [
      documentSchema.parse({ ...template, active_revision: 5 }),
    ]),
  );
  await guide.findByRole("option", { name: "通讯录研发 · v5" });
  expect(
    guide.getByRole("link", { name: "Continue with Mika" }),
  ).toHaveAttribute(
    "href",
    "/v8/chat?quickStart=requirement&template=tpl&revision=2",
  );
  fireEvent.change(guide.getByRole("combobox"), { target: { value: "tpl:5" } });
  expect(
    guide.getByRole("link", { name: "Continue with Mika" }),
  ).toHaveAttribute(
    "href",
    "/v8/chat?quickStart=requirement&template=tpl&revision=5",
  );
});

it("offers native runtime setup and manual issue creation without a Mika", async () => {
  st.agents.mockResolvedValue([]);
  mount("zh-Hans");
  fireEvent.click(await screen.findByRole("button", {name: "快速开始"}));
  const guide = within(screen.getByRole("dialog"));
  await guide.findByText("当前工作区还没有 Mika。");
  expect(guide.getByRole("link", {name: "查看运行时"})).toHaveAttribute("href", "/v8/runtimes");
  expect(guide.queryByRole("link", {name: "继续到 Mika"})).toBeNull();
  fireEvent.click(guide.getByRole("button", {name: "创建任务"}));
  expect(st.newIssue).toHaveBeenCalledWith("create-issue");
});

it("does not treat another user's private Mika as callable on a bookmarked requirement", async () => {
  st.agents.mockResolvedValue([{...mika, permission_mode: "private"}]);
  mount("en", true);
  await screen.findByText("You do not have access to an active Mika in this workspace.");
  expect(screen.queryByText("Ready to start")).toBeNull();
  expect(screen.queryByRole("link", {name: "Configure Mika"})).toBeNull();
  fireEvent.click(screen.getByRole("button", {name: "Create issue"}));
  expect(st.newIssue).toHaveBeenCalledWith("create-issue");
});

it.each([
  ["member", "", "Mika needs a runtime before it can start a workflow."],
  ["another", "r1", "You do not have access to an active Mika in this workspace."],
])("explains why the sole shared Mika from %s is unavailable", async (shared_by, runtime_id, notice) => {
  st.agents.mockResolvedValue([{ ...mika, shared_by, runtime_id, owner_id: shared_by }]);
  mount("en", true);
  expect(await screen.findByText(notice)).toBeVisible();
  expect(screen.queryByText("Ready to start")).toBeNull();
  expect(screen.queryByRole("link", {name: "Configure Mika"})).toBeNull();
  expect(screen.queryByRole("link", {name: "View runtimes"})).toBeNull();
  expect(screen.getByRole("button", {name: "Create issue"})).toBeVisible();
});

it("offers the existing binding editor to the owner of an unbound Mika", async () => {
  st.agents.mockResolvedValue([{...mika, runtime_id: "", owner_id: "member"}]);
  mount("en", true);
  expect(await screen.findByRole("link", {name: "Configure Mika"})).toHaveAttribute("href", "/v8/agents/mika?view=general");
  expect(screen.queryByText("Ready to start")).toBeNull();
});

it("retries a failed membership lookup in place and keeps a bound offline Mika usable", async () => {
  st.members.mockRejectedValueOnce(new Error("network"));
  mount("en", true);
  await screen.findByText("Could not check access to Mika. Try again.");
  expect(screen.queryByText("This workspace does not have a Mika yet.")).toBeNull();
  fireEvent.click(screen.getByRole("button", {name: "Retry"}));
  expect(await screen.findByText("Ready to start")).toBeVisible();
});
