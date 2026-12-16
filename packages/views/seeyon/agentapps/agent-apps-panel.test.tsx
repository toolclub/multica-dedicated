import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { Agent, AgentRuntime } from "@multica/core/types";
import { ApiError } from "@multica/core/api";
import { agentAppsApi, appOperationOptions, appViewSchema, type AgentApp, type AppOperation } from "@multica/core/seeyon/agentapps";
import en from "../../locales/en/agents.json";
import { AgentAppsPanel } from "./agent-apps-panel";

vi.mock("../../i18n", () => ({
 useLocale: () => "en",
  useT: () => ({ t: (selector: (value: typeof en) => string, params: Record<string, string | number> = {}) => selector(en).replace(/\{\{(\w+)\}\}/g, (_, key: string) => String(params[key] ?? "")) }),
}));

const agent = { id: "agent-a", name: "Agent A", workspace_id: "workspace", owner_id: "owner-a" } as Agent;
const runtime = { id: "runtime-a", name: "Codex (machine)", custom_name: "Runtime A", provider: "codex", status: "online", runtime_mode: "local" } as AgentRuntime;
function fixture(overrides: Record<string, unknown> = {}): AgentApp {
  return appViewSchema.parse({
    definition: { id: "figma", name: "Figma", icon: "figma", category: "design", description: "Create editable designs.", skills: ["figma-use"], skill_details: [{ name: "figma-use", description: "Work with the canvas." }] },
    installed: true, enabled: true, status: "connected", runtime_id: "runtime-a", provider: "codex", can_edit: true,
    selected_account_id: "account-a", accounts: [{ id: "account-a", label: "Design account", runtime_id: "runtime-a", provider: "codex", owner_id: "owner-a", status: "connected" }],
    tools: [{ name: "whoami", description: "Read account identity", enabled: true }, { name: "get_screenshot", description: "Read a design preview", enabled: true }], skill_count: 1,
    ...overrides,
  });
}
function pendingOperation(id = "operation"): AppOperation {
  return { id, agentId: "agent-a", appId: "figma", status: "awaiting_authorization", authorizationUrl: "https://www.figma.com/oauth/mcp?state=example", errorCode: "", expiresAt: "", automaticCallback: true };
}
let view: AgentApp;
beforeEach(() => {
  vi.spyOn(window, "open").mockReturnValue(null);
  view = fixture();
  vi.spyOn(agentAppsApi, "list").mockImplementation(async () => ({ items: [view] }));
  vi.spyOn(agentAppsApi, "catalog").mockImplementation(async () => ({ items: [view.definition] }));
  vi.spyOn(agentAppsApi, "detail").mockImplementation(async () => view);
  vi.spyOn(agentAppsApi, "operation").mockImplementation(async (_ws, id) => pendingOperation(id));
  vi.spyOn(agentAppsApi, "skill").mockResolvedValue({ name: "figma-use", description: "Work with the canvas.", content: "# Canvas workflow\nRead the design before editing." });
});
afterEach(() => { cleanup(); vi.restoreAllMocks(); });

function mount(canEdit = true, selectedRuntime = runtime, selectedAgent = agent) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const result = render(<QueryClientProvider client={client}><AgentAppsPanel agent={selectedAgent} runtime={selectedRuntime} wsId="workspace" canEdit={canEdit} /></QueryClientProvider>);
  return { ...result, client };
}

describe("agent application connections", () => {
  it("opens the connected app detail, loads skill content and saves tool choices", async () => {
    const setTools = vi.spyOn(agentAppsApi, "setTools").mockResolvedValue(view);
    mount();
    fireEvent.click(await screen.findByRole("button", { name: /Figma.*Connected/ }));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText("Design account")).toBeTruthy();
    fireEvent.click(within(dialog).getByText("figma-use"));
    expect(await within(dialog).findByText(/Canvas workflow/)).toBeTruthy();
    fireEvent.click(within(dialog).getByText("2 of 2 enabled").closest("summary")!);
    fireEvent.click(await within(dialog).findByRole("switch", { name: "whoami" }));
    await waitFor(() => expect(setTools).toHaveBeenCalledWith("workspace", "agent-a", "figma", ["get_screenshot"]));
  });

  it("opens a searchable catalog and moves to details in the same dialog", async () => {
    view = fixture({ installed: false, enabled: false, status: "not_connected", accounts: [], tools: [] });
    mount();
    fireEvent.click(screen.getByRole("button", { name: "Add app" }));
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText("Figma");
    fireEvent.change(within(dialog).getByRole("textbox", { name: "Search apps" }), { target: { value: "missing" } });
    expect(await within(dialog).findByText("No matching apps")).toBeTruthy();
    fireEvent.change(within(dialog).getByRole("textbox", { name: "Search apps" }), { target: { value: "figma" } });
    fireEvent.click(within(dialog).getByRole("button", { name: /Figma/ }));
    expect(await within(dialog).findByRole("textbox", { name: "Account name" })).toBeTruthy();
    expect(screen.getAllByRole("dialog")).toHaveLength(1);
    fireEvent.click(within(dialog).getByRole("button", { name: "Back" }));
    expect(await within(dialog).findByRole("textbox", { name: "Search apps" })).toBeTruthy();
  });

  it("keeps the installed card after a runtime change and requires fresh authorization", async () => {
    view = fixture({ status: "runtime_changed", runtime_id: "runtime-b" });
    const connect = vi.spyOn(agentAppsApi, "connect").mockResolvedValue(pendingOperation());
    mount(true, { ...runtime, id: "runtime-b" });
    fireEvent.click(await screen.findByRole("button", { name: /Figma.*Reconnect on this runtime/ }));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText(/This account is unavailable on the current runtime/)).toBeTruthy();
    expect(within(dialog).getByRole("button", { name: "Reconnect" })).not.toBeDisabled();
    expect(within(dialog).queryByRole("button", { name: "Use this account" })).toBeNull();
    fireEvent.click(within(dialog).getByRole("button", { name: "Reconnect" }));
    await waitFor(() => expect(connect).toHaveBeenCalledWith("workspace", "agent-a", "figma", { label: "Design account", accountId: undefined }));
  });

  it("starts a new account when agent ownership changed instead of reusing the previous owner's account", async () => {
    view = fixture({ status: "needs_authorization" });
    const connect = vi.spyOn(agentAppsApi, "connect").mockResolvedValue(pendingOperation());
    mount(true, runtime, { ...agent, owner_id: "owner-b" });
    fireEvent.click(await screen.findByRole("button", { name: /Figma.*Sign-in required/ }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: "Reconnect" }));
    await waitFor(() => expect(connect).toHaveBeenCalledWith("workspace", "agent-a", "figma", { label: "Design account", accountId: undefined }));
    expect(within(dialog).getByText("Design account")).toBeTruthy();
    expect(within(dialog).queryByRole("button", { name: "Use this account" })).toBeNull();
  });

  it("reauthorizes the existing account only when its runtime, provider and owner still match", async () => {
    view = fixture({ status: "needs_authorization", accounts: [{ id: "account-a", label: "Design account", runtime_id: "runtime-a", provider: "codex", owner_id: "owner-a", status: "needs_authorization" }] });
    const connect = vi.spyOn(agentAppsApi, "connect").mockResolvedValue(pendingOperation());
    mount();
    fireEvent.click(await screen.findByRole("button", { name: /Figma.*Sign-in required/ }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: "Reconnect" }));
    await waitFor(() => expect(connect).toHaveBeenCalledWith("workspace", "agent-a", "figma", { label: "Design account", accountId: "account-a" }));
  });

  it("keeps a managed connector usable when switching execution providers on the same machine", async () => {
    view = fixture({ runtime_id: "pi-runtime", provider: "pi", daemon_id: "machine", accounts: [{ id: "account-a", label: "Design account", runtime_id: "claude-runtime", provider: "claude", authorization_provider: "claude", owner_id: "owner-a", daemon_id: "machine", status: "connected" }] });
    const connect = vi.spyOn(agentAppsApi, "connect").mockResolvedValue(pendingOperation());
    mount(true, { ...runtime, id: "pi-runtime", provider: "pi" });
    fireEvent.click(await screen.findByRole("button", { name: /Figma.*Connected/ }));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText("Tools are provided by the Claude Code connector.")).toBeTruthy();
    expect(within(dialog).getAllByText("Authorization: Claude Code connector").length).toBeGreaterThan(0);
    expect(within(dialog).queryByText(/This account is unavailable/)).toBeNull();
    fireEvent.click(within(dialog).getByRole("button", { name: "Reconnect" }));
    await waitFor(() => expect(connect).toHaveBeenCalledWith("workspace", "agent-a", "figma", { label: "Design account", accountId: "account-a" }));
  });

  it("retains a managed account on another machine without reusing its authorization", async () => {
    view = fixture({ status: "runtime_changed", runtime_id: "pi-runtime", provider: "pi", daemon_id: "new-machine", accounts: [{ id: "account-a", label: "Design account", runtime_id: "claude-runtime", provider: "claude", authorization_provider: "claude", owner_id: "owner-a", daemon_id: "old-machine", status: "connected" }] });
    const connect = vi.spyOn(agentAppsApi, "connect").mockResolvedValue(pendingOperation());
    mount(true, { ...runtime, id: "pi-runtime", provider: "pi" });
    fireEvent.click(await screen.findByRole("button", { name: /Figma.*Reconnect on this runtime/ }));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText("Design account")).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Reconnect" }));
    await waitFor(() => expect(connect).toHaveBeenCalledWith("workspace", "agent-a", "figma", { label: "Design account", accountId: undefined }));
  });

  it.each(["pi", "cursor", "future-executor"])("offers a managed connection for a new %s execution runtime", async (provider) => {
    view = fixture({ installed: false, status: "not_connected", provider, accounts: [], definition: { id: "figma", name: "Figma", supported_providers: [], default_authorization_provider: "claude", authorization_providers: {} } });
    mount(true, { ...runtime, provider });
    fireEvent.click(screen.getByRole("button", { name: "Add app" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: /Figma/ }));
    expect(await within(dialog).findByText(/Multica manages this connection for this agent/)).toBeTruthy();
    expect(within(dialog).getByRole("button", { name: "Connect" })).not.toBeDisabled();
  });

  it("shows installation commands only when the execution machine cannot find an authorizer", async () => {
    view = fixture({ installed: false, status: "not_connected", accounts: [] });
    const connect = vi.spyOn(agentAppsApi, "connect").mockRejectedValueOnce(
      new ApiError("authorizer_install_required", 409, "Conflict", { code: "authorizer_install_required" }),
    ).mockResolvedValueOnce({ ...pendingOperation(), authorizationProvider: "codex-managed" });
    mount();
    fireEvent.click(screen.getByRole("button", { name: "Add app" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: /Figma/ }));
    fireEvent.click(await within(dialog).findByRole("button", { name: /^Connect$/ }));
    const alert = await within(dialog).findByRole("alert");
    for (const command of ["curl -fsSL https://claude.ai/install.sh | bash", "npm install -g opencode-ai", "npm install -g @openai/codex"]) {
      expect(within(alert).getByText(command)).toBeTruthy();
    }
    fireEvent.click(within(dialog).getByRole("button", { name: /^Connect$/ }));
    await waitFor(() => expect(connect).toHaveBeenCalledTimes(2));
    expect(within(dialog).queryByText("npm install -g @openai/codex")).toBeNull();
  });

  it("allows read-only inspection without exposing connection management", async () => {
    view = fixture({ can_edit: false });
    mount(false);
    fireEvent.click(await screen.findByRole("button", { name: /Figma.*Connected/ }));
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText("Design account");
    expect(within(dialog).queryByRole("button", { name: "Remove from agent" })).toBeNull();
    expect(within(dialog).queryByRole("button", { name: "Disconnect" })).toBeNull();
    fireEvent.click(within(dialog).getByText("2 of 2 enabled").closest("summary")!);
    expect(await within(dialog).findByRole("switch", { name: "whoami" })).toHaveAttribute("aria-disabled", "true");
  });

  it("waits for server confirmation before removing an app", async () => {
    let finish: (() => void) | undefined;
    const remove = vi.spyOn(agentAppsApi, "remove").mockImplementation(() => new Promise<void>((resolve) => { finish = resolve; }));
    mount();
    fireEvent.click(await screen.findByRole("button", { name: /Figma.*Connected/ }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: "Remove from agent" }));
    fireEvent.click(within(dialog).getByRole("button", { name: /^Remove$/ }));
    await waitFor(() => expect(remove).toHaveBeenCalledWith("workspace", "agent-a", "figma"));
    expect(within(dialog).getByText("Design account")).toBeTruthy();
    finish?.();
    await within(dialog).findByRole("textbox", { name: "Search apps" });
  });

  it("resumes authorization after closing the dialog and only submits a valid loopback callback", async () => {
    view = fixture({ installed: false, enabled: false, status: "not_connected", accounts: [], tools: [] });
    const operation: AppOperation = { id: "operation", agentId: "agent-a", appId: "figma", status: "awaiting_authorization", authorizationUrl: "https://www.figma.com/oauth/mcp?state=example", errorCode: "", expiresAt: "", automaticCallback: false };
    vi.spyOn(agentAppsApi, "connect").mockResolvedValue(operation);
    vi.spyOn(agentAppsApi, "operation").mockResolvedValue(operation);
    const callback = vi.spyOn(agentAppsApi, "callback").mockImplementation(async () => {
      view = fixture();
      return { ...operation, status: "connected" };
    });
    mount();
    fireEvent.click(screen.getByRole("button", { name: "Add app" }));
    let dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: /Figma/ }));
    fireEvent.click(await within(dialog).findByRole("button", { name: /^Connect$/ }));
    expect(await within(dialog).findByRole("button", { name: "Retry" })).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    fireEvent.click(screen.getByRole("button", { name: "Add app" }));
    dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: /Figma/ }));
    const field = await within(dialog).findByLabelText("Authorization callback URL");
    fireEvent.change(field, { target: { value: "https://unrelated.example/callback?code=code&state=example" } });
    expect(within(dialog).getByRole("button", { name: "Complete connection" })).toBeDisabled();
    const url = "http://127.0.0.1:1234/callback?code=code&state=example";
    fireEvent.change(field, { target: { value: url } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Complete connection" }));
    await waitFor(() => expect(callback).toHaveBeenCalledWith("workspace", "operation", url));
    expect(await within(dialog).findByText("Design account")).toBeTruthy();
  });

  it("opens Figma from the Connect click and preserves a submitted callback while authorization settles", async () => {
    view = fixture({ installed: false, status: "not_connected", accounts: [] });
    const operation = { ...pendingOperation(), automaticCallback: false };
    vi.spyOn(agentAppsApi, "connect").mockResolvedValue(operation);
    vi.spyOn(agentAppsApi, "operation").mockResolvedValue(operation);
    const callback = vi.spyOn(agentAppsApi, "callback").mockResolvedValue(operation);
    const replace = vi.fn();
    const popup = { closed: false, close: vi.fn(), document: { title: "", body: { textContent: "" } }, location: { replace } };
    vi.mocked(window.open).mockReturnValue(popup as unknown as Window);

    mount();
    fireEvent.click(screen.getByRole("button", { name: "Add app" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: /Figma/ }));
    fireEvent.click(await within(dialog).findByRole("button", { name: /^Connect$/ }));
    expect(window.open).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(replace).toHaveBeenCalledWith(operation.authorizationUrl));
    expect(within(dialog).queryByRole("link", { name: "Open authorization page" })).toBeNull();

    const field = await within(dialog).findByLabelText("Authorization callback URL");
    const url = "http://127.0.0.1:1234/callback?code=code&state=example";
    fireEvent.change(field, { target: { value: url } });
    fireEvent.blur(field);
    const submit = within(dialog).getByRole("button", { name: "Complete connection" });
    fireEvent.click(submit);
    await waitFor(() => expect(callback).toHaveBeenCalledWith("workspace", operation.id, url));
    await waitFor(() => expect(submit).not.toBeDisabled());
    expect(field).toHaveValue(url);
    expect(field).toHaveAttribute("aria-invalid", "false");
  });

  it("shows the saved connection immediately even when a pending callback response arrives late", async () => {
    view = fixture({ installed: false, status: "not_connected", accounts: [], tools: [] });
    const operation = { ...pendingOperation(), automaticCallback: false };
    const connected = { ...operation, status: "connected" as const, authorizationUrl: "" };
    const detail = vi.mocked(agentAppsApi.detail);
    const poll = vi.mocked(agentAppsApi.operation).mockResolvedValue(operation);
    vi.spyOn(agentAppsApi, "connect").mockResolvedValue(operation);
    let finishCallback!: (result: AppOperation) => void;
    const callback = vi.spyOn(agentAppsApi, "callback").mockReturnValue(
      new Promise<AppOperation>((resolve) => { finishCallback = resolve; }),
    );
    const { client } = mount();
    fireEvent.click(screen.getByRole("button", { name: "Add app" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: /Figma/ }));
    fireEvent.click(await within(dialog).findByRole("button", { name: /^Connect$/ }));
    const input = await within(dialog).findByLabelText("Authorization callback URL");
    fireEvent.change(input, { target: { value: "http://127.0.0.1:1234/callback?code=code&state=example" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Complete connection" }));
    await waitFor(() => expect(callback).toHaveBeenCalledOnce());
    expect(within(dialog).getByText("Confirming the connection...")).toBeVisible();

    let finishDetail!: (result: AgentApp) => void;
    detail.mockReturnValue(new Promise<AgentApp>((resolve) => { finishDetail = resolve; }));
    view = fixture();
    poll.mockResolvedValue(connected);
    const options = appOperationOptions("workspace", operation.id);
    await act(async () => { await client.invalidateQueries(options); });
    expect(await within(dialog).findByText("Connected", { exact: true })).toBeVisible();
    expect(within(dialog).queryByText("Confirming the connection...")).toBeNull();

    await act(async () => { finishCallback(operation); });
    await waitFor(() => expect(client.isMutating()).toBe(0));
    expect(client.getQueryData<AppOperation>(options.queryKey)?.status).toBe("connected");
    expect(within(dialog).queryByLabelText("Authorization callback URL")).toBeNull();

    await act(async () => { finishDetail(view); });
    expect(await within(dialog).findByText("Design account")).toBeVisible();
    fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
    expect(await screen.findByRole("button", { name: /Figma.*Connected/ })).toBeVisible();
  });

  it("replaces callback progress with an error and starts a new connection on retry", async () => {
    view = fixture({ installed: false, status: "not_connected", accounts: [] });
    const operation = { ...pendingOperation(), automaticCallback: false };
    const next = { ...pendingOperation("new-operation"), automaticCallback: false };
    vi.mocked(agentAppsApi.operation).mockImplementation(async (_ws, id) => id === operation.id ? operation : next);
    const connect = vi.spyOn(agentAppsApi, "connect").mockResolvedValueOnce(operation).mockResolvedValueOnce(next);
    let finish!: (result: AppOperation) => void;
    vi.spyOn(agentAppsApi, "callback").mockReturnValue(new Promise((resolve) => { finish = resolve; }));
    mount();

    fireEvent.click(screen.getByRole("button", { name: "Add app" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: /Figma/ }));
    fireEvent.change(await within(dialog).findByRole("textbox", { name: "Account name" }), { target: { value: "Design account" } });
    fireEvent.click(within(dialog).getByRole("button", { name: /^Connect$/ }));
    const input = await within(dialog).findByLabelText("Authorization callback URL");
    fireEvent.change(input, { target: { value: "http://127.0.0.1:1234/callback?code=code&state=example" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Complete connection" }));
    expect(await within(dialog).findByText("Confirming the connection...")).toBeVisible();

    await act(async () => { finish({ ...operation, status: "failed", errorCode: "authorization_denied", authorizationUrl: "" }); });
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("Authorization failed");
    expect(within(dialog).queryByText("Confirming the connection...")).toBeNull();
    fireEvent.click(within(dialog).getByRole("button", { name: "Reconnect" }));
    expect(await within(dialog).findByLabelText("Authorization callback URL")).toHaveValue("");
    expect(connect).toHaveBeenNthCalledWith(2, "workspace", "agent-a", "figma", { label: "Design account", accountId: undefined });
  });

  it.each([false, true])("completes desktop authorization without manual input (native listener=%s)", async (nativeListener) => {
    view = fixture({ installed: false, status: "not_connected", accounts: [] });
    const operation = { ...pendingOperation(), automaticCallback: false };
    const url = "http://127.0.0.1:1234/callback?code=code&state=example";
    let finish: ((value: string | { nativeCallback: true }) => void) | undefined;
    const authorizeFigma = vi.fn(() => new Promise<string | { nativeCallback: true }>((resolve) => { finish = resolve; }));
    vi.stubGlobal("desktopAPI", { authorizeFigma });
    vi.spyOn(agentAppsApi, "connect").mockResolvedValue(operation);
    const poll = vi.spyOn(agentAppsApi, "operation").mockResolvedValue(operation);
    const callback = vi.spyOn(agentAppsApi, "callback").mockResolvedValue(operation);
    try {
      const { client } = mount();
      fireEvent.click(screen.getByRole("button", { name: "Add app" }));
      const dialog = await screen.findByRole("dialog");
      fireEvent.click(await within(dialog).findByRole("button", { name: /Figma/ }));
      fireEvent.click(await within(dialog).findByRole("button", { name: /^Connect$/ }));
      await waitFor(() => expect(authorizeFigma).toHaveBeenCalledWith(operation.authorizationUrl));
      expect(window.open).not.toHaveBeenCalled();
      expect(within(dialog).queryByLabelText("Authorization callback URL")).toBeNull();
      await act(async () => { finish?.(nativeListener ? { nativeCallback: true } : url); });
      if (nativeListener) expect(callback).not.toHaveBeenCalled();
      else await waitFor(() => expect(callback).toHaveBeenCalledWith("workspace", operation.id, url));
      expect(within(dialog).queryByLabelText("Authorization callback URL")).toBeNull();
      view = fixture();
      poll.mockResolvedValue({ ...operation, status: "connected" });
      await act(async () => { await client.invalidateQueries(appOperationOptions("workspace", operation.id)); });
      expect(await within(dialog).findByText("Design account")).toBeTruthy();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("completes automatic authorization without requiring the recovery input", async () => {
    view = fixture({ installed: false, enabled: false, status: "not_connected", accounts: [], tools: [] });
    const operation: AppOperation = { id: "auto-operation", agentId: "agent-a", appId: "figma", status: "awaiting_authorization", authorizationUrl: "https://www.figma.com/oauth/mcp?state=example", errorCode: "", expiresAt: "", automaticCallback: true };
    let finish: ((value: AppOperation) => void) | undefined;
    const completion = new Promise<AppOperation>((resolve) => { finish = resolve; });
    vi.spyOn(agentAppsApi, "connect").mockResolvedValue(operation);
    vi.spyOn(agentAppsApi, "operation").mockReturnValue(completion);
    const callback = vi.spyOn(agentAppsApi, "callback");
    mount();
    fireEvent.click(screen.getByRole("button", { name: "Add app" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: /Figma/ }));
    fireEvent.click(await within(dialog).findByRole("button", { name: /^Connect$/ }));
    expect(await within(dialog).findByText("After approval, your connection status updates automatically.")).toBeTruthy();
    expect(within(dialog).queryByLabelText("Authorization callback URL")).toBeNull();
    view = fixture();
    finish?.({ ...operation, status: "connected" });
    expect(await within(dialog).findByText("Design account")).toBeTruthy();
    expect(callback).not.toHaveBeenCalled();
  });

  it("distinguishes an outdated execution CLI from an unsupported provider", async () => {
    view = fixture({ status: "unsupported", reason: "daemon_update_required" });
    mount();
    fireEvent.click(await screen.findByRole("button", { name: /Figma.*Update the runtime CLI/ }));
    const dialog = await screen.findByRole("dialog");
    expect((await within(dialog).findAllByText("Update the runtime CLI to manage app connections.")).length).toBeGreaterThan(0);
    expect(within(dialog).getByRole("button", { name: "Reconnect" })).toBeDisabled();
  });

  it("explains the local connector requirements independently of the execution provider", async () => {
    view = { ...fixture(), status: "unsupported", reason: "native_runtime_unavailable", provider: "claude", definition: { ...fixture().definition, supportedProviders: [], defaultAuthorizationProvider: "claude" } };
    mount(true, { ...runtime, provider: "claude" });
    fireEvent.click(await screen.findByRole("button", { name: /Figma.*Runtime not supported/ }));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText("Update Multica CLI on the execution machine to use the Claude Code connector.")).toBeTruthy();
    expect(within(dialog).getByRole("button", { name: "Reconnect" })).toBeDisabled();
  });

  it("explicitly checks a connection and reflects a revoked account", async () => {
    const refresh = vi.spyOn(agentAppsApi, "refresh").mockImplementation(async () => {
      view = fixture({ status: "needs_authorization", accounts: [{ id: "account-a", label: "Design account", runtime_id: "runtime-a", provider: "codex", owner_id: "owner-a", status: "needs_authorization" }] });
      return view;
    });
    mount();
    fireEvent.click(await screen.findByRole("button", { name: /Figma.*Connected/ }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: "Check connection" }));
    await waitFor(() => expect(refresh).toHaveBeenCalledWith("workspace", "agent-a", "figma"));
    expect((await within(dialog).findAllByText("Sign-in required")).length).toBeGreaterThan(0);
  });

  it("resumes the same server operation after a page reload and another Connect action", async () => {
    view = fixture({ installed: false, enabled: false, status: "not_connected", accounts: [], tools: [] });
    const operation = pendingOperation("existing-operation");
    const connect = vi.spyOn(agentAppsApi, "connect").mockResolvedValue(operation);
    const first = mount();
    fireEvent.click(screen.getByRole("button", { name: "Add app" }));
    let dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: /Figma/ }));
    fireEvent.click(await within(dialog).findByRole("button", { name: /^Connect$/ }));
    await within(dialog).findByRole("button", { name: "Retry" });
    first.unmount();
    first.client.clear();
    mount();
    fireEvent.click(screen.getByRole("button", { name: "Add app" }));
    dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: /Figma/ }));
    fireEvent.click(await within(dialog).findByRole("button", { name: /^Connect$/ }));
    expect(await within(dialog).findByRole("button", { name: "Retry" })).toBeTruthy();
    expect(connect).toHaveBeenCalledTimes(2);
    expect(agentAppsApi.operation).toHaveBeenLastCalledWith("workspace", "existing-operation");
  });

  it("does not request an old completed operation after reopening the app or a backend restart", async () => {
    view = fixture({ installed: false, enabled: false, status: "not_connected", accounts: [], tools: [] });
    const completed = { ...pendingOperation("finished-operation"), status: "connected" as const };
    vi.spyOn(agentAppsApi, "connect").mockImplementation(async () => { view = fixture(); return completed; });
    const operation = vi.spyOn(agentAppsApi, "operation").mockResolvedValue(completed);
    mount();
    fireEvent.click(screen.getByRole("button", { name: "Add app" }));
    let dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: /Figma/ }));
    fireEvent.click(await within(dialog).findByRole("button", { name: /^Connect$/ }));
    await within(dialog).findByText("Design account");
    await within(dialog).findByRole("button", { name: "Add another account" });
    const requests = operation.mock.calls.length;
    operation.mockRejectedValue(new Error("operation_not_found"));
    fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    fireEvent.click(await screen.findByRole("button", { name: /Figma.*Connected/ }));
    dialog = await screen.findByRole("dialog");
    await within(dialog).findByText("Design account");
    expect(operation).toHaveBeenCalledTimes(requests);
    expect(within(dialog).queryByText("Could not load apps.")).toBeNull();
  });

  it.each([404, 410])("recovers an unavailable pending operation (HTTP %s) without retaining its callback or blocking Connect", async (status) => {
    view = fixture({ installed: false, enabled: false, status: "not_connected", accounts: [], tools: [] });
    const initial = { ...pendingOperation("unavailable-operation"), automaticCallback: false };
    const next = { ...pendingOperation("new-operation"), authorizationUrl: "https://www.figma.com/oauth/mcp?state=new-state", automaticCallback: false };
    let reject: ((error: unknown) => void) | undefined;
    const unavailable = new Promise<AppOperation>((_resolve, fail) => { reject = fail; });
    const operations = vi.spyOn(agentAppsApi, "operation").mockImplementation((_ws, id) => id === initial.id ? unavailable : Promise.resolve(next));
    const connect = vi.spyOn(agentAppsApi, "connect").mockResolvedValueOnce(initial).mockResolvedValueOnce(next);
    mount();
    fireEvent.click(screen.getByRole("button", { name: "Add app" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: /Figma/ }));
    fireEvent.click(await within(dialog).findByRole("button", { name: /^Connect$/ }));
    await within(dialog).findByRole("button", { name: "Retry" });
    fireEvent.change(within(dialog).getByLabelText("Authorization callback URL"), { target: { value: "http://127.0.0.1:1234/callback?code=old-code&state=example" } });
    reject?.(new ApiError("operation_not_found", status, ""));
    expect(await within(dialog).findByText("Authorization expired. Start a new connection.")).toBeTruthy();
    expect(within(dialog).getByRole("button", { name: "Reconnect" })).not.toBeDisabled();
    expect(within(dialog).getAllByRole("button", { name: "Back" })).toHaveLength(2);
    expect(within(dialog).queryByRole("link", { name: "Open authorization page" })).toBeNull();
    if (status === 410) {
      fireEvent.click(within(dialog).getAllByRole("button", { name: "Back" })[1]!);
      expect(await within(dialog).findByRole("textbox", { name: "Search apps" })).toBeTruthy();
      fireEvent.click(await within(dialog).findByRole("button", { name: /Figma/ }));
    }
    fireEvent.click(await within(dialog).findByRole("button", { name: status === 410 ? /^Connect$/ : "Reconnect" }));
    expect(await within(dialog).findByLabelText("Authorization callback URL")).toHaveValue("");
    expect(connect).toHaveBeenCalledTimes(2);
    expect(operations.mock.calls.filter((call) => call[1] === initial.id)).toHaveLength(1);
  });
});

it("removes a server binding while its original runtime is offline, after explaining credential cleanup", async () => {
  view = fixture({ status: "runtime_offline" });
  const forget = vi.spyOn(agentAppsApi, "forget").mockResolvedValue();
  const disconnect = vi.spyOn(agentAppsApi, "disconnectAccount");
  mount(true, { ...runtime, status: "offline" });
  fireEvent.click(await screen.findByRole("button", { name: /Figma/ }));
  const dialog = await screen.findByRole("dialog");
  fireEvent.click((await within(dialog).findAllByRole("button", { name: "Remove binding only" }))[0]!);
  expect(within(dialog).getByRole("alert")).toHaveTextContent("Credentials may remain");
  expect(forget).not.toHaveBeenCalled();
  fireEvent.click(within(dialog).getByRole("button", { name: "Remove binding" }));
  await waitFor(() => expect(forget).toHaveBeenCalledWith("workspace", "agent-a", "figma", ""));
  expect(disconnect).not.toHaveBeenCalled();
});

it("shows Windows installation help for a Windows execution machine", async () => {
  view = fixture({ installed: false, status: "not_connected", accounts: [] });
  vi.spyOn(agentAppsApi, "connect").mockRejectedValue(new ApiError("missing", 409, "", { code: "authorizer_install_required" }));
  mount(true, { ...runtime, metadata: { os: "windows" } });
  fireEvent.click(screen.getByRole("button", { name: "Add app" }));
  const dialog = await screen.findByRole("dialog");
  fireEvent.click(await within(dialog).findByRole("button", { name: /Figma/ }));
  fireEvent.click(await within(dialog).findByRole("button", { name: "Connect" }));
  expect(await within(dialog).findByText("irm https://claude.ai/install.ps1 | iex")).toBeVisible();
  expect(within(dialog).queryByText("curl -fsSL https://claude.ai/install.sh | bash")).toBeNull();
});

it("uses the generic desktop authorization API for another registered app", async () => {
  view = fixture({ installed: false, status: "not_connected", accounts: [], definition: { id: "docs", name: "Docs" } });
  const op = { ...pendingOperation("docs-operation"), appId: "docs", automaticCallback: false, authorizationUrl: "https://docs.example/authorize" };
  vi.spyOn(agentAppsApi, "connect").mockResolvedValue(op);
  vi.spyOn(agentAppsApi, "operation").mockResolvedValue(op);
  const authorizeApp = vi.fn(() => Promise.resolve({ nativeCallback: true as const }));
  vi.stubGlobal("desktopAPI", { authorizeApp });
  try {
    mount();
    fireEvent.click(screen.getByRole("button", { name: "Add app" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: /Docs/ }));
    fireEvent.click(await within(dialog).findByRole("button", { name: "Connect" }));
    await waitFor(() => expect(authorizeApp).toHaveBeenCalledWith("docs", op.authorizationUrl, "en"));
  } finally { vi.unstubAllGlobals(); }
});
