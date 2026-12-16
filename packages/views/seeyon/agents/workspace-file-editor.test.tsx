import { afterEach, expect, it, vi } from "vitest";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiError } from "@multica/core/api";
import en from "../../locales/en/agents.json";
import { WorkspaceFileEditor } from "./workspace-file-editor";
vi.mock("../../i18n", () => ({
  useT: () => ({ t: (select: (value: typeof en) => string) => select(en) }),
}));
const request = vi.hoisted(() => vi.fn<(path: string, init?: RequestInit) => Promise<unknown>>());
vi.mock("@multica/core/api", async (original) => ({
  ...await original<typeof import("@multica/core/api")>(),
  api: { requestJSON: request },
}));
const options = vi.fn();
const start = vi.fn();
const operation = vi.fn();
const base = "/api/seeyon/agents/workspace-files";
const file = {
  path: "AGENTS.md",
  content: "# Original rules",
  checksum: "a".repeat(64),
  read_at: "2026-11-14",
  writable: true,
  readonly_reason: "",
  source: "workspace",
  scope: "workspace",
};
const readOp = {
  id: "read-op",
  agent_id: "agent",
  runtime_id: "runtime",
  path: "AGENTS.md",
  action: "read",
  status: "completed",
  error_code: "",
  result: file,
};
const clients: QueryClient[] = [];
function setup(onBusyChange?: (busy: boolean) => void) {
  if (!options.getMockImplementation()) options.mockResolvedValue({
    agent_id: "agent",
    runtime_id: "runtime",
    local_root: "/work/test",
    supported: true,
    reason: "",
    paths: [{ path: "AGENTS.md", label: "AGENTS.md" }],
  });
  request.mockImplementation(async (path, init) => {
    if (path === `${base}/options?agent_id=agent`) return options();
    if (path === base && init?.method === "POST")
      return start(JSON.parse(String(init.body)));
    if (path.startsWith(`${base}/`)) return operation(path.slice(base.length + 1));
    throw new Error(`Unexpected request: ${path}`);
  });
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  clients.push(client);
  return render(
    <QueryClientProvider client={client}>
      <WorkspaceFileEditor
        userId="user"
        wsId="ws"
        agentId="agent"
        onBusyChange={onBusyChange}
      />
    </QueryClientProvider>,
  );
}
afterEach(() => {
  cleanup();
  clients.forEach((c) => c.clear());
  clients.length = 0;
  vi.resetAllMocks();
});
async function readAndEdit() {
  await waitFor(() =>
    expect(
      screen.getByRole("button", { name: "Read current file" }),
    ).toBeEnabled(),
  );
  fireEvent.click(screen.getByRole("button", { name: "Read current file" }));
  fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
  fireEvent.change(screen.getByRole("textbox", { name: "File content" }), {
    target: { value: "# Updated rules" },
  });
}

it.each([
  ["runtime_offline", en.plaza.runtime_offline],
  ["runtime_upgrade_required", en.plaza.workspace_files.runtime_upgrade],
  ["workspace_binding_missing", en.plaza.workspace_files.installation_required],
])("explains %s and restores file access after refreshing", async (reason, hint) => {
  options
    .mockResolvedValueOnce({ agent_id: "agent", supported: false, reason })
    .mockResolvedValue({
      agent_id: "agent",
      runtime_id: "runtime",
      local_root: "/work/test",
      supported: true,
      paths: [{ path: "AGENTS.md", label: "AGENTS.md" }],
    });
  setup();
  expect(await screen.findByText(hint)).toBeVisible();
  expect(screen.getByRole("button", { name: en.plaza.workspace_files.read })).toBeDisabled();
  fireEvent.click(screen.getByRole("button", { name: en.plaza.refresh }));
  await waitFor(() =>
    expect(screen.getByRole("button", { name: en.plaza.workspace_files.read })).toBeEnabled(),
  );
});

it("offers refresh when the availability request fails", async () => {
  options.mockRejectedValue(new Error("connection lost"));
  setup();
  expect(await screen.findByRole("alert")).toHaveTextContent(en.plaza.workspace_files.access_failed);
  expect(screen.queryByText(en.plaza.workspace_files.unsupported)).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: en.plaza.refresh })).toBeEnabled();
});

it("reads current content before enabling editing and waits for the write receipt", async () => {
  start
    .mockResolvedValueOnce(readOp)
    .mockResolvedValueOnce({
      ...readOp,
      id: "write-op",
      action: "write",
      status: "pending",
      result: null,
    });
  let finish!: (op: typeof readOp) => void;
  operation
    .mockResolvedValueOnce(readOp)
    .mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    );
  setup();
  expect(
    screen.queryByRole("button", { name: "Edit" }),
  ).not.toBeInTheDocument();
  await readAndEdit();
  fireEvent.click(screen.getByRole("button", { name: "Save to workspace" }));
  await waitFor(() => expect(start).toHaveBeenCalledTimes(2));
  expect(start.mock.calls[1]![0]).toMatchObject({
    action: "write",
    expected_checksum: file.checksum,
    content: "# Updated rules",
    path: "AGENTS.md",
  });
  expect(
    screen.queryByText(en.plaza.workspace_files.saved),
  ).not.toBeInTheDocument();
  await waitFor(() => expect(finish).toBeDefined());
  finish({
    ...readOp,
    id: "write-op",
    action: "write",
    result: { ...file, content: "# Updated rules", checksum: "b".repeat(64) },
  });
  expect(await screen.findByText(en.plaza.workspace_files.saved)).toBeVisible();
  expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
});
it("preserves draft on checksum conflict and reads the latest file for comparison", async () => {
  start
    .mockResolvedValueOnce(readOp)
    .mockResolvedValueOnce({ ...readOp, id: "write-op" })
    .mockResolvedValueOnce({ ...readOp, id: "new-read" });
  operation
    .mockResolvedValueOnce(readOp)
    .mockResolvedValueOnce({
      ...readOp,
      id: "write-op",
      action: "write",
      status: "failed",
      error_code: "checksum_conflict",
      result: null,
    })
    .mockResolvedValueOnce({
      ...readOp,
      id: "new-read",
      result: {
        ...file,
        content: "# External change",
        checksum: "c".repeat(64),
      },
    });
  setup();
  await readAndEdit();
  fireEvent.click(screen.getByRole("button", { name: "Save to workspace" }));
  expect(
    await screen.findByText(en.plaza.workspace_files.conflict),
  ).toBeVisible();
  expect(screen.getByRole("textbox")).toHaveValue("# Updated rules");
  expect(
    screen.getByRole("button", { name: "Save to workspace" }),
  ).toBeDisabled();
  fireEvent.click(
    screen.getByRole("button", { name: "Read latest and keep draft" }),
  );
  expect(await screen.findByText("# External change")).toBeVisible();
  expect(screen.getByRole("textbox")).toHaveValue("# Updated rules");
});
it("rechecks an unconfirmed submission with the same request ID and content", async () => {
  start
    .mockResolvedValueOnce(readOp)
    .mockRejectedValueOnce(new Error("network lost"))
    .mockResolvedValueOnce({ ...readOp, id: "write-op", action: "write" });
  operation
    .mockResolvedValueOnce(readOp)
    .mockResolvedValueOnce({
      ...readOp,
      id: "write-op",
      action: "write",
      result: { ...file, content: "# Updated rules" },
    });
  setup();
  await readAndEdit();
  fireEvent.click(screen.getByRole("button", { name: "Save to workspace" }));
  fireEvent.click(await screen.findByRole("button", { name: "Check result" }));
  await waitFor(() => expect(start).toHaveBeenCalledTimes(3));
  expect(start.mock.calls[2]![0]).toEqual(start.mock.calls[1]![0]);
});
it("does not allow generated read-only files to be edited", async () => {
  start.mockResolvedValue(readOp);
  operation.mockResolvedValue({
    ...readOp,
    result: { ...file, writable: false, readonly_reason: "generated" },
  });
  setup();
  await waitFor(() =>
    expect(
      screen.getByRole("button", { name: "Read current file" }),
    ).toBeEnabled(),
  );
  fireEvent.click(screen.getByRole("button", { name: "Read current file" }));
  expect(
    await screen.findByText(en.plaza.workspace_files.readonly),
  ).toBeVisible();
  expect(
    screen.queryByRole("button", { name: "Edit" }),
  ).not.toBeInTheDocument();
});

it("treats an expired write as unconfirmed and requires reading current content before another write", async () => {
  start
    .mockResolvedValueOnce(readOp)
    .mockResolvedValueOnce({
      ...readOp,
      id: "expired-write",
      action: "write",
      status: "expired",
      result: null,
    })
    .mockResolvedValueOnce({ ...readOp, id: "reconcile-read", action: "read" });
  operation
    .mockResolvedValueOnce(readOp)
    .mockResolvedValueOnce({
      ...readOp,
      id: "expired-write",
      action: "write",
      status: "expired",
      error_code: "workspace_file_result_unconfirmed",
      result: null,
    })
    .mockResolvedValueOnce({
      ...readOp,
      id: "reconcile-read",
      result: { ...file, content: "# Updated rules", checksum: "b".repeat(64) },
    });
  setup();
  await readAndEdit();
  fireEvent.click(screen.getByRole("button", { name: "Save to workspace" }));
  expect(
    await screen.findByText(en.plaza.workspace_files.uncertain),
  ).toBeVisible();
  expect(screen.getByRole("textbox", { name: "File content" })).toHaveValue(
    "# Updated rules",
  );
  expect(
    screen.getByRole("button", { name: "Save to workspace" }),
  ).toBeDisabled();
  expect(
    screen.queryByText(en.plaza.workspace_files.failed),
  ).not.toBeInTheDocument();
  fireEvent.click(
    screen.getByRole("button", { name: "Read latest and keep draft" }),
  );
  await waitFor(() => expect(start).toHaveBeenCalledTimes(3));
  expect(start.mock.calls[2]![0]).toMatchObject({
    action: "read",
    path: "AGENTS.md",
  });
  await waitFor(() =>
    expect(
      screen.getByRole("button", { name: "Save to workspace" }),
    ).toBeEnabled(),
  );
  expect(screen.getByRole("textbox", { name: "File content" })).toHaveValue(
    "# Updated rules",
  );
});

it("does not lock navigation forever after permission to check a write is revoked", async () => {
  start
    .mockResolvedValueOnce(readOp)
    .mockResolvedValueOnce({
      ...readOp,
      id: "revoked-write",
      action: "write",
      status: "pending",
      result: null,
    });
  operation
    .mockResolvedValueOnce(readOp)
    .mockRejectedValueOnce(
      new ApiError("permission revoked", 403, "Forbidden"),
    );
  const onBusyChange = vi.fn();
  setup(onBusyChange);
  await readAndEdit();
  fireEvent.click(screen.getByRole("button", { name: "Save to workspace" }));
  await screen.findByRole("alert");
  await waitFor(() => expect(onBusyChange).toHaveBeenLastCalledWith(false));
  expect(screen.getByRole("textbox", { name: "File content" })).toHaveValue(
    "# Updated rules",
  );
  expect(
    screen.getByRole("button", { name: "Save to workspace" }),
  ).toBeDisabled();
});

it.each([
  ["workspace_file_invalid_text", en.plaza.binding.invalid_file],
  ["workspace_file_not_regular", en.plaza.binding.invalid_file],
  ["workspace_file_too_large", en.plaza.binding.invalid_file],
  ["workspace_file_root_invalid", en.plaza.binding.invalid_root],
  ["workspace_file_root_changed", en.plaza.binding.unverified_root],
  ["workspace_file_root_unavailable", en.plaza.binding.unverified_root],
])("retires the displayed file and cached snapshot on %s", async (code, expected) => {
  const bound = {
    agent_id: "agent", runtime_id: "runtime", binding_source: "manual",
    local_root: "/work/test", supported: true, reason: "", snapshot: file,
    paths: [{ path: "AGENTS.md", label: "AGENTS.md" }],
  };
  options.mockResolvedValue(bound);
  start.mockResolvedValueOnce(readOp).mockResolvedValueOnce({ ...readOp, id: "second" });
  operation.mockResolvedValueOnce(readOp).mockImplementationOnce(() => {
    options.mockResolvedValue({ ...bound, snapshot: null });
    return { ...readOp, id: "second", status: "failed", error_code: code, result: null };
  });
  setup();
  const read = await screen.findByRole("button", { name: en.plaza.workspace_files.read });
  await waitFor(() => expect(read).toBeEnabled());
  fireEvent.click(read);
  expect(await screen.findByRole("button", { name: "Edit" })).toBeEnabled();
  fireEvent.click(screen.getByRole("button", { name: en.plaza.workspace_files.reread }));
  expect(await screen.findByText(expected + " " + en.plaza.binding.rules_withdrawn)).toBeVisible();
  expect(screen.queryByText(file.content)).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: en.plaza.workspace_files.read })).toBeEnabled();
});

it("displays a localized hint for a missing AGENTS.md", async () => {
  const missing = { ...readOp, result: null, status: "failed", error_code: "workspace_file_missing" };
  start.mockResolvedValue(missing);
  operation.mockResolvedValue(missing);
  setup();
  const read = screen.getByRole("button", { name: en.plaza.workspace_files.read });
  await waitFor(() => expect(read).toBeEnabled());
  fireEvent.click(read);
  expect(await screen.findByText(en.plaza.binding.missing)).toBeVisible();
  expect(screen.getByText(en.plaza.workspace_files.hint)).toBeVisible();
  expect(screen.queryByText(missing.error_code)).not.toBeInTheDocument();
});
