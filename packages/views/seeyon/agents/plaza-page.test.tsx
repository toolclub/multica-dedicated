import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  cleanup,
  within,
} from "@testing-library/react";
import { ApiError } from "@multica/core/api";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import translations from "../../locales/en/agents.json";
import { AgentPlazaPage } from "./plaza-page";
import {
  plazaApi,
  plazaKeys,
  type PlazaOperation,
  type PlazaListing,
} from "@multica/core/seeyon/agents";

const request = vi.hoisted(() => vi.fn<(path: string, init?: RequestInit) => Promise<unknown>>());
vi.mock("@multica/core/api", async (original) => ({
  ...await original<typeof import("@multica/core/api")>(),
  api: { requestJSON: request },
}));
const installations = vi.fn();
const installation = {
  agent_id: "installed",
  name: "My engineer",
  workspace_id: "ws",
  runtime_id: "runtime",
  local_root: "/existing/own-workspace",
  listing_id: "listing",
  release_id: "old",
  operation_id: "old-operation",
  version: 1,
  product_line: "v8",
  package_sha256: "old-sha",
};

const navigation = vi.hoisted(() => ({
  pathname: "/test/agents/plaza",
  searchParams: new URLSearchParams(),
  replace: vi.fn(),
}));
const context = vi.hoisted(() => ({ workspaceId: "ws", userId: "user" }));
vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => context.workspaceId,
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string } }) => unknown) =>
    selector({ user: { id: context.userId } }),
}));
vi.mock("../../i18n", () => ({
  useT: () => ({
    t: (
      selector: (r: typeof translations) => string,
      vars?: Record<string, unknown>,
    ) => {
      let result = selector(translations);
      for (const [k, v] of Object.entries(vars ?? {}))
        result = result.replaceAll(`{{${k}}}`, String(v));
      return result;
    },
  }),
}));
vi.mock("@multica/core/paths", async (original) => ({
  ...await original<typeof import("@multica/core/paths")>(),
  useWorkspacePaths: () => ({
    agentDetail: (id: string) => `/test/agents/${id}`,
    chatWithAgent: (id: string) => `/test/chat?agent=${id}`,
    chatSession: (id: string) => `/test/chat?session=${id}`,
  }),
}));
vi.mock("./operation-workbench", () => ({
  OperationWorkbench: ({
    selectedSessionId,
    operations,
    onOperation,
  }: {
    selectedSessionId: string;
    operations: PlazaOperation[];
    onOperation: (id: string) => void;
  }) => (
    <div
      data-testid="workbench"
      data-session={selectedSessionId}
      data-order={operations.map((op) => op.id).join(",")}
    >
      {operations.map((op) => (
        <button
          key={op.id}
          onClick={() => onOperation(op.id)}
          aria-label={`Switch ${op.id}`}
        >
          {op.selection.name}
        </button>
      ))}
      Execution workbench
    </div>
  ),
}));
vi.mock("./bootstrap-manager", () => ({
  BootstrapManager: () => <div>Baseline manager</div>,
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => navigation,
  AppLink: ({ href, children, ...props }: React.ComponentProps<"a">) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
}));
vi.mock("@multica/core/workspace/queries", async (original) => ({
  ...await original<typeof import("@multica/core/workspace/queries")>(),
  agentListOptions: () => ({
    queryKey: ["test-agents"],
    queryFn: async () => [
      {
        id: "source",
        owner_id: "user",
        workspace_id: "ws",
        name: "Engineer",
        runtime_id: "runtime",
        archived_at: null,
      },
    ],
  }),
  memberListOptions: () => ({
    queryKey: ["test-members"],
    queryFn: async () => [],
  }),
}));
vi.mock("@multica/core/runtimes/queries", () => ({
  runtimeListOptions: () => ({
    queryKey: ["test-runtimes"],
    queryFn: async () => [
      {
        id: "runtime",
        owner_id: "user",
        workspace_id: "ws",
        name: "Codex",
        runtime_mode: "local",
        status: "online",
      },
    ],
  }),
}));
vi.mock("@multica/core/projects/queries", () => ({
  projectListOptions: () => ({
    queryKey: ["test-projects"],
    queryFn: async () => [{ id: "project", title: "Product" }],
  }),
}));
vi.mock("../../agents/components/runtime-picker", () => ({
  RuntimePicker: ({
    selectedRuntimeId,
    onSelect,
    disabled,
  }: {
    disabled?: boolean;
    selectedRuntimeId: string;
    onSelect: (id: string) => void;
  }) => (
    <label>
      Runtime
      <select
        value={selectedRuntimeId}
        disabled={disabled}
        onChange={(e) => onSelect(e.target.value)}
      >
        <option value="">Choose</option>
        <option value="runtime">My runtime</option>
      </select>
    </label>
  ),
}));
vi.mock("../../agents/components/model-dropdown", () => ({
  ModelDropdown: () => <div>Model picker</div>,
}));

const listing: PlazaListing = {
  id: "listing",
  ownerId: "publisher",
  author: "Publisher",
  name: "Engineer",
  description: "Reliable engineering",
  role: "backend",
  productLine: "v8",
  releaseId: "release",
  version: 1,
  sha256: "abc",
  requirements: {
    productLine: "v8",
    composeVersion: "2026.09.20.3",
    toolkitRevision: "",
    nodeMajor: 18,
    platforms: ["darwin"],
    providers: ["codex"],
  },
  fileCount: 1,
  createdAt: "",
  updatedAt: "",
  canManage: false,
  canPublish: false,
  canWithdraw: false,
};
const operation: PlazaOperation = {
  id: "op",
  ownerId: "user",
  workspaceId: "ws",
  kind: "install",
  state: "pending",
  selection: {
    name: "Engineer 2",
    localRoot: "/workspace/v8",
    runtimeId: "runtime",
    sourceAgentId: "",
    productLine: "v8",
    installMode: "existing",
  },
  sessionId: "session",
  taskId: "task",
  releaseId: "release",
  agentId: "",
  errorCode: "",
  missingRepositories: [],
  workspaceConflicts: [],
  draft: null,
  snapshot: null,
  composeVersion: "",
  stage: "",
  createdAt: "",
  updatedAt: "",
};
let client: QueryClient;
beforeEach(() => {
  context.workspaceId = "ws";
  context.userId = "user";
  navigation.pathname = "/test/agents/plaza";
  navigation.searchParams = new URLSearchParams();
  navigation.replace.mockReset();
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  vi.spyOn(plazaApi, "list").mockResolvedValue({ items: [listing] });
  installations.mockReset().mockResolvedValue({ items: [] });
  request.mockImplementation(async (path, init) => {
    if (path === "/api/seeyon/agents/workspace-files/options?agent_id=source") return {agent_id: "source", runtime_id: "runtime", local_root: "/linked", binding_source: "manual"};
    if (path === "/api/seeyon/agents/memory?agent_id=source&view=publication") {
      const row = { id: "selected", scope: "agent", agent_id: "source", kind: "experience", status: "searchable", title: "Incoming return inspection", category: "Receiving", checksum: "revision", publishable: true };
      return { items: [row, { ...row, id: "hidden", title: "Private workstation", publishable: false }, { ...row, id: "inherited", title: "Inherited row", scope: "listing" }] };
    }
    if (path === "/api/seeyon/agents/roles") return { roles: [] };
    if (path.includes("/capabilities")) return { release_id: "release", sha256: "sha", agent: { description: "", instructions: "", recommended_provider: "codex", skills: [], mcp_servers: {} }, requirements: {}, files: [] };
    if (path === "/api/seeyon/agents/installations" &&
        new Headers(init?.headers).get("X-Workspace-ID") === "ws")
      return installations();
    throw new Error(`Unexpected request: ${path}`);
  });
  vi.spyOn(plazaApi, "operations").mockResolvedValue({ items: [] });
  vi.spyOn(plazaApi, "operation").mockResolvedValue(operation);
});
afterEach(() => {
  cleanup();
  client.clear();
  vi.restoreAllMocks();
});
function page() {
  return render(
    <QueryClientProvider client={client}>
      <AgentPlazaPage />
    </QueryClientProvider>,
  );
}
async function installForm() {
  page();
  fireEvent.click(await screen.findByRole("button", { name: "Install agent" }));
  fireEvent.change(screen.getByLabelText("Runtime"), {
    target: { value: "runtime" },
  });
  fireEvent.change(
    screen.getByLabelText("Workspace directory on the selected machine"),
    { target: { value: "/workspace/v8" } },
  );
  await waitFor(() =>
    expect(
      screen.getByRole("button", { name: "Start assembly and installation" }),
    ).toBeEnabled(),
  );
}

describe("installation records", () => {
  function openRecords() {
    page();
    fireEvent.click(screen.getByRole("button", {
      name: translations.plaza.lifecycle.installation_records,
    }));
  }

  it.each([403, 500])("distinguishes pending, HTTP %i, and recovered results", async (status) => {
    let fail!: (reason: Error) => void;
    installations.mockImplementationOnce(() => new Promise((_resolve, reject) => {
      fail = reject;
    })).mockResolvedValueOnce({ items: [installation] });
    openRecords();
    expect(screen.getByRole("status")).toHaveTextContent(translations.plaza.loading);
    expect(screen.queryByText(translations.plaza.catalog.no_installations)).not.toBeInTheDocument();
    fail(new ApiError("Installations failed", status, "Request failed"));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      translations.plaza.records.installations_load_failed,
    );
    expect(screen.queryByText(translations.plaza.catalog.no_installations)).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: translations.plaza.retry }));
    expect(await screen.findByRole("button", { name: installation.name })).toBeVisible();
  });

  it("shows the empty state after a successful empty response", async () => {
    openRecords();
    expect(await screen.findByText(translations.plaza.catalog.no_installations)).toBeVisible();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("reports a refresh failure even if there is cached installation data", async () => {
    installations.mockResolvedValueOnce({ items: [installation] });
    openRecords();
    await screen.findByRole("button", { name: installation.name });
    installations.mockRejectedValueOnce(new ApiError("Unavailable", 503, "Unavailable"));
    await act(async () => client.invalidateQueries({
      queryKey: plazaKeys.installations("user", "ws"),
    }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      translations.plaza.records.installations_load_failed,
    );
    expect(screen.queryByRole("button", { name: installation.name })).not.toBeInTheDocument();
    expect(screen.queryByText(translations.plaza.catalog.no_installations)).not.toBeInTheDocument();
  });
});

describe("Agent Plaza installation UI", () => {
  it("sends explicit new Workspace/full-access intent and clears token before the request completes", async () => {
    let finish!: (op: PlazaOperation) => void;
    const install = vi.spyOn(plazaApi, "install").mockImplementation(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    );
    await installForm();
    expect(screen.getByText(translations.plaza.memory_manager.install_impact)).toBeVisible();
    expect(
      screen.queryByLabelText(translations.plaza.helper),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByText(translations.plaza.system_helper_hint),
    ).not.toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Workspace installation"), {
      target: { value: "new" },
    });
    fireEvent.change(screen.getByLabelText("GitLab server"), {
      target: { value: "https://git.example" },
    });
    fireEvent.change(screen.getByLabelText("GitLab username"), {
      target: { value: "me" },
    });
    const token = screen.getByLabelText("GitLab token");
    fireEvent.change(token, { target: { value: "secret-for-cloning" } });
    expect(token).toHaveAttribute("type", "password");
    expect(screen.getByText(/Full Access:/)).toBeInTheDocument();
    fireEvent.click(
      screen.getByRole("button", { name: "Start assembly and installation" }),
    );
    await waitFor(() => expect(install).toHaveBeenCalledTimes(1));
    expect(install.mock.calls[0]?.[1]).toMatchObject({
      installMode: "new",
      helperAgentId: "",
      productLine: "v8",
      name: "Engineer 2",
      localRoot: "/workspace/v8",
    });
    expect(install.mock.calls[0]?.[2]).toMatchObject({
      token: "secret-for-cloning",
    });
    expect(token).toHaveValue("");
    expect(
      JSON.stringify(
        client
          .getMutationCache()
          .getAll()
          .map((m) => m.state.variables),
      ),
    ).not.toContain("secret-for-cloning");
    expect(
      JSON.stringify(
        client
          .getQueryCache()
          .getAll()
          .map((q) => q.queryKey),
      ),
    ).not.toContain("secret-for-cloning");
    expect(
      screen.queryByText("Installation and registration completed"),
    ).not.toBeInTheDocument();
    finish(operation);
    await screen.findByText("Queued");
  });
  it("separates new and update intents and restores the new-agent draft", async () => {
    installations.mockResolvedValue({ items: [{ ...installation, local_root: "/bound" }] });
    const install = vi.spyOn(plazaApi, "install").mockResolvedValue(operation);
    await installForm();
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "My new engineer" } });
    fireEvent.change(screen.getByLabelText("Workspace installation"), { target: { value: "existing" } });
    fireEvent.change(screen.getByLabelText(translations.plaza.project), { target: { value: "project" } });
    expect(screen.getByText(translations.plaza.reuse_directory_hint)).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: translations.plaza.update_install }));
    expect(screen.getByLabelText(translations.plaza.update_target)).toHaveValue("installed");
    expect(screen.getByLabelText(translations.plaza.update_target)).not.toHaveTextContent(translations.plaza.create_new_agent);
    expect(screen.getByLabelText("Workspace directory on the selected machine")).toHaveValue("/bound");
    expect(screen.getByLabelText("Runtime")).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: translations.plaza.new_install }));
    expect(screen.getByLabelText("Name")).toHaveValue("My new engineer");
    expect(screen.getByLabelText("Workspace directory on the selected machine")).toHaveValue("/workspace/v8");
    expect(screen.getByLabelText("Workspace installation")).toHaveValue("existing");
    expect(screen.getByLabelText(translations.plaza.project)).toHaveValue("project");
    expect(screen.getByLabelText("Runtime")).toBeEnabled();
    fireEvent.click(screen.getByRole("button", { name: "Start assembly and installation" }));
    await waitFor(() => expect(install).toHaveBeenCalled());
    expect(install.mock.calls[0]?.[1]).toMatchObject({ name: "My new engineer", localRoot: "/workspace/v8", runtimeId: "runtime", installMode: "existing", projectId: "project" });
    expect(install.mock.calls[0]?.[1].targetAgentId).toBeUndefined();
  });
  it("allows existing workspace identity reuse and does not report pending work as complete", async () => {
    const install = vi.spyOn(plazaApi, "install").mockResolvedValue(operation);
    await installForm();
    fireEvent.change(screen.getByLabelText("Workspace installation"), {
      target: { value: "existing" },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "Start assembly and installation" }),
    );
    await waitFor(() => expect(install).toHaveBeenCalled());
    expect(install.mock.calls[0]?.[2]).toBeUndefined();
    expect(
      screen.queryByRole("link", { name: "Start conversation" }),
    ).not.toBeInTheDocument();
    client.setQueryData(plazaKeys.operation("user", "op", "ws"), {
      ...operation,
      state: "completed",
      agentId: "created",
    });
    expect(
      await screen.findByRole("link", { name: "Start conversation" }),
    ).toHaveAttribute("href", "/test/chat?agent=created");
  });
  it("blocks new workspace submission until GitLab identity is complete", async () => {
    const install = vi.spyOn(plazaApi, "install");
    await installForm();
    fireEvent.change(screen.getByLabelText("Workspace installation"), {
      target: { value: "new" },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "Start assembly and installation" }),
    );
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "A new Workspace needs a GitLab identity",
    );
    expect(install).not.toHaveBeenCalled();
  });
});

describe("capability update and recovery", () => {
  it("updates the selected installed agent without changing its binding or daily model", async () => {
    installations.mockResolvedValue({ items: [installation] });
    const install = vi.spyOn(plazaApi, "install").mockResolvedValue(operation);
    page();
    fireEvent.click(
      await screen.findByRole("button", { name: "Explore capabilities" }),
    );
    fireEvent.click(
      await screen.findByRole("button", { name: /Update capability/ }),
    );
    expect(
      screen.getByLabelText("Workspace directory on the selected machine"),
    ).toHaveValue("/existing/own-workspace");
    expect(
      screen.getByLabelText("Workspace directory on the selected machine"),
    ).toBeDisabled();
    expect(screen.getByLabelText("Name")).toBeDisabled();
    expect(screen.getByLabelText("Runtime")).toBeDisabled();
    expect(screen.getByRole("button", { name: translations.plaza.update_install })).toHaveAttribute("aria-pressed", "true");
    expect(screen.queryByLabelText(translations.plaza.install_target)).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Workspace installation")).not.toBeInTheDocument();
    expect(screen.getByText(translations.plaza.update_scope_hint)).toBeVisible();
    expect(screen.getByText(translations.plaza.update_files_hint)).toBeVisible();
    expect(screen.queryByText("Model picker")).not.toBeInTheDocument();
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Start update" }),
      ).toBeEnabled(),
    );
    fireEvent.click(
      screen.getByRole("button", { name: "Start update" }),
    );
    await waitFor(() => expect(install).toHaveBeenCalled());
    expect(install.mock.calls[0]?.[1]).toMatchObject({
      targetAgentId: "installed",
      name: "My engineer",
      runtimeId: "runtime",
      localRoot: "/existing/own-workspace",
      installMode: "existing",
    });
  });
  it("offers an explicit retry after cancellation", async () => {
    const cancelled = { ...operation, state: "cancelled" };
    vi.mocked(plazaApi.operations).mockResolvedValue({ items: [cancelled] });
    vi.mocked(plazaApi.operation).mockResolvedValue(cancelled);
    const retry = vi.spyOn(plazaApi, "retry").mockResolvedValue(operation);
    page();
    fireEvent.click(screen.getByRole("button", { name: "Operations" }));
    fireEvent.click(
      await screen.findByRole("button", { name: "View progress" }),
    );
    fireEvent.click(await screen.findByRole("button", { name: "Retry" }));
    await waitFor(() =>
      expect(retry).toHaveBeenCalledWith("op", undefined, "ws"),
    );
  });
});

describe("private draft review", () => {
  it("removes a reviewed image and clears approval without editing its base64", async () => {
    const image = {
      path: "skills/example/diagram.png",
      encoding: "base64" as const,
      content:
        "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a1ioAAAAASUVORK5CYII=",
      sha256: "sha",
    };
    const draft: PlazaOperation = {
      ...operation,
      kind: "export",
      state: "awaiting_review",
      draft: {
        format: "seeyon.agent-package/v2",
        agent: {
          description: "Image skill",
          instructions: "Read image",
          conversation_starters: [],
          recommended_provider: "codex",
        },
        requirements: {
          product_line: "v8",
          compose_version: "1",
          node_major: 18,
          platforms: ["darwin"],
          providers: ["codex"],
        },
        files: [image],
      },
    };
    vi.mocked(plazaApi.operations).mockResolvedValue({ items: [draft] });
    vi.mocked(plazaApi.operation).mockResolvedValue(draft);
    const publish = vi
      .spyOn(plazaApi, "publish")
      .mockResolvedValue({ ...draft, state: "published" });
    page();
    fireEvent.click(screen.getByRole("button", { name: "Operations" }));
    fireEvent.click(
      await screen.findByRole("button", { name: "View progress" }),
    );
    const button = await screen.findByRole("button", {
      name: translations.plaza.publish_confirm,
    });
    fireEvent.click(screen.getByRole("checkbox", { name: translations.plaza.approve }));
    expect(button).toBeEnabled();
    expect(
      screen.queryByRole("textbox", { name: image.path }),
    ).not.toBeInTheDocument();
    fireEvent.click(screen.getByText(image.path));
    expect(screen.getByRole("img", { name: image.path })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "Remove file" }));
    expect(button).toBeDisabled();
    expect(
      screen.queryByRole("img", { name: image.path }),
    ).not.toBeInTheDocument();
    expect(publish).not.toHaveBeenCalled();
  });
  it("shows local entry titles and blocks publication after a pinned library entry changes", async () => {
    navigation.searchParams = new URLSearchParams("operation=op");
    const file = { path: `knowledge/entries/${"a".repeat(64)}.md`, sha256: "sha", content: "# Verify the receiving seal\n\nHold damaged boxes." };
    vi.mocked(plazaApi.operation).mockResolvedValue({
      ...operation, kind: "export", state: "awaiting_review",
      selection: { ...operation.selection, sourceAgentId: "source", memoryEntries: [{ id: "selected", checksum: "prior-version" }] },
      draft: {
        format: "seeyon.agent-package/v1",
        agent: { description: "", instructions: "Check the box", conversation_starters: [], recommended_provider: "codex" },
        requirements: { product_line: "v8", compose_version: "1", node_major: 18, providers: ["codex"], platforms: ["linux"] },
        files: [file],
      },
    });
    page();
    await screen.findByText("Workspace experiences (1)");
    expect(screen.getByText("Verify the receiving seal")).toBeVisible();
    expect(await screen.findByText(translations.plaza.publish_form.memory_selection_changed)).toHaveAttribute("role", "alert");
    fireEvent.click(screen.getByRole("checkbox", { name: translations.plaza.approve }));
    expect(screen.getByRole("button", { name: translations.plaza.publish_confirm })).toBeDisabled();
  });

  it("requires explicit review and clears approval after editing", async () => {
    const draft: PlazaOperation = {
      ...operation,
      kind: "export",
      state: "awaiting_review",
      draft: {
        format: "seeyon.agent-package/v1",
        agent: {
          description: "Useful knowledge",
          instructions: "Verify changes",
          conversation_starters: [],
          recommended_provider: "codex",
        },
        requirements: {
          product_line: "v8",
          compose_version: "2026.09.20.3",
          node_major: 18,
          platforms: ["darwin"],
          providers: ["codex"],
        },
        files: [
          {
            path: "knowledge/experience.md",
            content: "Use the contract tests",
            sha256: "sha",
          },
        ],
      },
    };
    vi.mocked(plazaApi.operations).mockResolvedValue({ items: [draft] });
    vi.mocked(plazaApi.operation).mockResolvedValue(draft);
    const publish = vi
      .spyOn(plazaApi, "publish")
      .mockResolvedValue({ ...draft, state: "published" });
    page();
    fireEvent.click(screen.getByRole("button", { name: "Operations" }));
    fireEvent.click(
      await screen.findByRole("button", { name: "View progress" }),
    );
    const button = await screen.findByRole("button", {
      name: translations.plaza.publish_confirm,
    });
    expect(button).toBeDisabled();
    expect(screen.getByRole("region", { name: translations.plaza.publish_form.agent_card })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: translations.plaza.publish_form.work_method })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: translations.plaza.publish_form.share_files })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: translations.plaza.publish_form.runtime_requirements })).toBeInTheDocument();
    const approval = screen.getByRole("checkbox", { name: translations.plaza.approve });
    fireEvent.click(approval);
    expect(button).toBeEnabled();
    fireEvent.change(screen.getByLabelText(translations.plaza.instructions), {
      target: { value: "Updated method" },
    });
    expect(button).toBeDisabled();
    fireEvent.click(approval);
    fireEvent.click(screen.getByRole("checkbox", { name: "linux" }));
    expect(button).toBeDisabled();
    fireEvent.click(approval);
    fireEvent.click(button);
    await waitFor(() => expect(publish).toHaveBeenCalledTimes(1));
    expect(publish.mock.calls[0]?.[2].agent.instructions).toBe(
      "Updated method",
    );
  });
});

describe("publisher selection", () => {
  it("infers product from the source workspace and exports selected local capabilities", async () => {
    const prepare = vi
      .spyOn(plazaApi, "prepare")
      .mockResolvedValue({ ...operation, kind: "export" });
    page();
    fireEvent.click(screen.getByRole("button", { name: "Publish my agent" }));
    await screen.findByRole("option", { name: "Engineer" });
    expect(screen.queryByLabelText("Product line")).not.toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Source agent"), {
      target: { value: "source" },
    });
    expect(await screen.findByDisplayValue("/linked")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "Role tag: Development" }));
    const tagSearch = await screen.findByPlaceholderText("Search or create a tag...");
    fireEvent.change(tagSearch, {
      target: { value: "Code review" },
    });
    fireEvent.click(screen.getByRole("option", { name: 'Create "Code review"' }));
    expect(screen.getByRole("button", { name: "Role tag: Code review" })).toHaveTextContent("Code review");

    fireEvent.change(
      screen.getByLabelText("Workspace directory on the selected machine"),
      { target: { value: "/workspace/comi" } },
    );
    expect(screen.queryByLabelText("GitLab token")).not.toBeInTheDocument();
    expect(screen.queryByText(/Full Access:/)).not.toBeInTheDocument();
    const begin = screen.getByRole("button", {
      name: translations.plaza.begin_export,
    });
    await waitFor(() => expect(begin).toBeEnabled());
    fireEvent.click(begin);
    await waitFor(() => expect(prepare).toHaveBeenCalled());
    expect(prepare.mock.calls[0]?.[0]).toMatchObject({
      sourceAgentId: "source",
      runtimeId: "runtime",
      localRoot: "/workspace/comi",
      productLine: "",
      role: "tag:Code review",
      personalSkills: true,
      ruleExtensions: true,
      memoryMode: "none",
    });
  });

  it("shares only explicitly selected source experiences and directory entries", async () => {
    const prepare = vi.spyOn(plazaApi, "prepare").mockResolvedValue({ ...operation, kind: "export" });
    page();
    fireEvent.click(screen.getByRole("button", { name: "Publish my agent" }));
    await screen.findByRole("option", { name: "Engineer" });
    fireEvent.change(screen.getByLabelText("Source agent"), { target: { value: "source" } });
    await screen.findByDisplayValue("/linked");
    const selectAll = await screen.findByRole("checkbox", { name: "Select all shown (1)" });
    expect(selectAll).not.toBeChecked();
    expect(screen.queryByLabelText("Private workstation")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Inherited row")).not.toBeInTheDocument();
    fireEvent.click(selectAll);
    fireEvent.click(screen.getByRole("checkbox", { name: translations.plaza.memory }));
    fireEvent.click(screen.getByRole("button", { name: translations.plaza.begin_export }));
    await waitFor(() => expect(prepare).toHaveBeenCalled());
    expect(prepare.mock.calls[0]?.[0]).toMatchObject({ memoryEntries: [{ id: "selected", checksum: "revision" }], memoryMode: "entries" });
  });

  it("prepares a new version of the managed listing instead of a duplicate listing", async () => {
    vi.mocked(plazaApi.list).mockResolvedValue({
      items: [
        { ...listing, canManage: true, canPublish: true, canWithdraw: true },
      ],
    });
    const prepare = vi
      .spyOn(plazaApi, "prepare")
      .mockResolvedValue({ ...operation, kind: "export" });
    page();
    fireEvent.click(
      await screen.findByRole("button", { name: "Explore capabilities" }),
    );
    fireEvent.click(
      await screen.findByRole("button", { name: /Publish a new version/ }),
    );
    await screen.findByRole("option", { name: "Engineer" });
    fireEvent.change(screen.getByLabelText("Source agent"), {
      target: { value: "source" },
    });
    fireEvent.change(
      screen.getByLabelText("Workspace directory on the selected machine"),
      { target: { value: "/workspace/v8" } },
    );
    const begin = screen.getByRole("button", {
      name: translations.plaza.begin_export,
    });
    await waitFor(() => expect(begin).toBeEnabled());
    fireEvent.click(begin);
    await waitFor(() => expect(prepare).toHaveBeenCalled());
    expect(prepare.mock.calls[0]?.[0].listingId).toBe("listing");
    expect(prepare.mock.calls[0]?.[0].memoryEntries).toBeUndefined();
    expect(prepare.mock.calls[0]?.[0].role).toBe("");
  });
});

describe("catalog search", () => {
  it("queries the server for listings outside the initially loaded page", async () => {
    const older = { ...listing, id: "older", name: "Historical specialist" };
    vi.mocked(plazaApi.list).mockImplementation(async (query) => ({
      items: query === "Historical" ? [older] : [listing],
    }));
    page();
    await screen.findByText("Engineer");
    fireEvent.change(
      screen.getByRole("textbox", { name: translations.plaza.catalog.search }),
      {
        target: { value: "Historical" },
      },
    );
    await waitFor(() =>
      expect(plazaApi.list).toHaveBeenCalledWith(
        "Historical",
        "ws",
        expect.objectContaining({ role: "", author: "" }),
      ),
    );
    expect(
      await screen.findByText("Historical specialist"),
    ).toBeInTheDocument();
  });
});

describe("Plaza restoration and permission affordances", () => {
  it.each(["workspace", "account"])(
    "clears private form state when switching %s",
    async (kind) => {
      const currentPage = page();
      fireEvent.click(
        await screen.findByRole("button", { name: "Install agent" }),
      );
      fireEvent.change(
        screen.getByLabelText("Workspace directory on the selected machine"),
        {
          target: { value: "/private/workspace" },
        },
      );
      fireEvent.change(screen.getByLabelText("GitLab token"), {
        target: { value: "private-fixture-value" },
      });
      if (kind === "workspace") {
        context.workspaceId = "other-workspace";
        navigation.pathname = "/other/agents/plaza";
      } else context.userId = "other-user";
      currentPage.rerender(
        <QueryClientProvider client={client}>
          <AgentPlazaPage />
        </QueryClientProvider>,
      );
      expect(screen.queryByLabelText("GitLab token")).not.toBeInTheDocument();
      await waitFor(() =>
        expect(plazaApi.list).toHaveBeenCalledWith(
          "",
          context.workspaceId,
          expect.any(Object),
        ),
      );
      fireEvent.click(
        await screen.findByRole("button", { name: "Install agent" }),
      );
      expect(screen.getByLabelText("GitLab token")).toHaveValue("");
      expect(
        screen.getByLabelText("Workspace directory on the selected machine"),
      ).toHaveValue("");
      expect(
        client.getQueryData([
          ...plazaKeys.listings(context.userId, context.workspaceId),
          "catalog",
          "",
          "",
          "",
        ]),
      ).toBeDefined();
    },
  );
  it("restores the operation and selected attempt from its own URL", async () => {
    navigation.searchParams = new URLSearchParams(
      "operation=op&session=old-session",
    );
    page();
    await waitFor(() =>
      expect(plazaApi.operation).toHaveBeenCalledWith("op", "ws"),
    );
    expect(await screen.findByTestId("workbench")).toHaveAttribute(
      "data-session",
      "old-session",
    );
    expect(
      screen.queryByRole("link", { name: "Open execution conversation" }),
    ).not.toBeInTheDocument();
  });
  it("offers the default tags and identifies the automatic helper as system", async () => {
    page();
    fireEvent.click(screen.getByRole("button", { name: "Publish my agent" }));
    await screen.findByRole("option", { name: "Engineer" });
    const role = screen.getByRole("button", { name: "Role tag: Development" });
    fireEvent.click(role);
    const roleOptions = await screen.findByRole("listbox");
    expect(within(roleOptions).getAllByRole("option").map((item) => item.textContent))
      .toEqual(["Product", "Development", "Testing"]);
    const tagSearch = screen.getByPlaceholderText("Search or create a tag...");
    fireEvent.change(tagSearch, { target: { value: "  PRODUCT " } });
    expect(within(roleOptions).getAllByRole("option")).toHaveLength(1);
    expect(within(roleOptions).getByRole("option", { name: "Product" })).toBeVisible();
    fireEvent.click(within(roleOptions).getByRole("option", { name: "Product" }));
    expect(screen.getByRole("button", { name: "Role tag: Product" })).toBeVisible();
    expect(screen.getByRole("region", { name: translations.plaza.publish_form.source_environment })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: translations.plaza.publish_form.share_contents })).toBeInTheDocument();
    expect(screen.getByText("System")).not.toBeVisible();
    fireEvent.click(screen.getByText(translations.plaza.publish_form.advanced));
    expect(screen.getByText("System")).toBeVisible();
    expect(
      screen.getByRole("option", { name: "Automatic execution assistant" }),
    ).toBeInTheDocument();
  });
  it("lets a workspace administrator withdraw without pretending to be the publisher", async () => {
    vi.mocked(plazaApi.list).mockResolvedValue({
      items: [
        { ...listing, canManage: false, canPublish: false, canWithdraw: true },
      ],
    });
    page();
    fireEvent.click(
      await screen.findByRole("button", { name: "Explore capabilities" }),
    );
    await screen.findByRole("button", { name: "Withdraw listing" });
    expect(
      screen.queryByRole("button", { name: "Publish a new version" }),
    ).not.toBeInTheDocument();
  });
});

describe("explicit retry navigation", () => {
  it("names unavailable repository checkouts in the installation error", async () => {
    navigation.searchParams = new URLSearchParams("operation=op");
    vi.mocked(plazaApi.operation).mockResolvedValue({
      ...operation,
      kind: "install",
      state: "failed",
      errorCode: "workspace_compose_failed",
      missingRepositories: ["repos/app", "repos/dependency"],
      workspaceConflicts: [{ path: ".cursor/mcp.json", reason: "cursor-project-mcp-conflict" }],
    });
    page();
    expect(await screen.findByText(translations.plaza.missing_sources)).toBeVisible();
    expect(screen.getByText("repos/app")).toBeVisible();
    expect(screen.getByText("repos/dependency")).toBeVisible();
    expect(screen.getByText(".cursor/mcp.json")).toBeVisible();
    expect(screen.getByText(translations.plaza.workspace_conflict["cursor-project-mcp-conflict"])).toBeVisible();
  });
  it("opens the new current attempt after an explicit retry while retaining history", async () => {
    navigation.searchParams = new URLSearchParams(
      "operation=op&session=old-session",
    );
    vi.mocked(plazaApi.operation).mockResolvedValue({
      ...operation,
      state: "failed",
    });
    vi.spyOn(plazaApi, "retry").mockResolvedValue({
      ...operation,
      sessionId: "new-session",
      state: "running",
    });
    page();
    fireEvent.click(await screen.findByRole("button", { name: "Retry" }));
    await waitFor(() =>
      expect(navigation.replace).toHaveBeenCalledWith(
        "/test/agents/plaza?operation=op",
      ),
    );
    expect(screen.getByTestId("workbench")).toHaveAttribute("data-session", "");
  });
});

it("keeps navigation mounted and ordered while a newly selected record loads", async () => {
  const older = {
    ...operation,
    id: "older",
    createdAt: "2026-11-01T00:00:00Z",
  };
  const newer = {
    ...operation,
    id: "newer",
    createdAt: "2026-11-02T00:00:00Z",
  };
  navigation.searchParams = new URLSearchParams("operation=newer");
  vi.mocked(plazaApi.operations).mockResolvedValue({ items: [newer, older] });
  let finish!: (op: PlazaOperation) => void;
  vi.mocked(plazaApi.operation).mockImplementation((id) =>
    id === "older"
      ? new Promise((resolve) => {
          finish = resolve;
        })
      : Promise.resolve(newer),
  );
  page();
  const nav = await screen.findByTestId("workbench");
  await waitFor(() => expect(nav).toHaveAttribute("data-order", "newer,older"));
  fireEvent.click(screen.getByRole("button", { name: "Switch older" }));
  await waitFor(() =>
    expect(plazaApi.operation).toHaveBeenCalledWith("older", "ws"),
  );
  expect(screen.getByTestId("workbench")).toBe(nav);
  expect(nav).toHaveAttribute("data-order", "newer,older");
  finish({ ...older, state: "failed" });
  await waitFor(() =>
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument(),
  );
  expect(screen.getByTestId("workbench")).toBe(nav);
  expect(nav).toHaveAttribute("data-order", "newer,older");
});
