import { afterEach, expect, it, vi } from "vitest";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  memorySyncOptions,
  memorySyncSchema,
} from "@multica/core/seeyon/agents";
import { MemorySyncPanel } from "./memory-sync-panel";
import en from "../../locales/en/agents.json";
vi.mock("../../i18n", () => ({
  useT: () => ({ t: (fn: (v: typeof en) => string) => fn(en) }),
}));
vi.mock("../../rich-content", () => ({
  RichContent: ({ content }: { content: string }) => <div>{content}</div>,
}));
const clients: QueryClient[] = [];
const request = vi.hoisted(() => vi.fn<(path: string, init?: RequestInit) => Promise<unknown>>());
vi.mock("@multica/core/api", async (original) => ({
  ...await original<typeof import("@multica/core/api")>(),
  api: { requestJSON: request },
}));
const status = vi.fn<(includeEntries: boolean) => Promise<unknown>>();
const start = vi.fn<(body: { agent_id: string; request_id: string }) => Promise<unknown>>();
const base = "/api/seeyon/agents/memory/sync";
const state = {
  agent_id: "agent",
  runtime_id: "runtime",
  local_root: "/work",
  supported: true,
  reason: "",
  status: "pending",
  desired_checksum: "new",
  confirmed_checksum: "old",
  confirmed_at: "2026-11-14T00:00:00Z",
  operation_id: "",
  error_code: "",
  entries: [
    {
      id: "memory",
      title: "My experience",
      kind: "experience",
      scope: "agent",
      checksum: "old",
      content: "Previous body",
    },
  ],
};
function setup(mode: "summary" | "details" | "files" = "details") {
  request.mockImplementation(async (path, init) => {
    if (path === base && init?.method === "POST")
      return start(JSON.parse(String(init.body)));
    if (path === `${base}?agent_id=agent`) return status(false);
    if (path === `${base}?agent_id=agent&include_entries=true`) return status(true);
    throw new Error(`Unexpected request: ${path}`);
  });
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  clients.push(client);
  const navigate = vi.fn();
  const view = render(
    <QueryClientProvider client={client}>
      <MemorySyncPanel
        userId="owner"
        wsId="ws"
        agentId="agent"
        mode={mode}
        onNavigate={navigate}
      />
    </QueryClientProvider>,
  );
  return { client, navigate, ...view };
}
afterEach(() => {
  cleanup();
  clients.splice(0).forEach((c) => c.clear());
  vi.resetAllMocks();
});
it("waits for a runtime receipt, and an edit after that returns the screen to pending", async () => {
  let current = { ...state };
  status.mockImplementation(async () => current);
  start.mockImplementation(
    async ({ request_id, agent_id }) => {
      current = { ...state, status: "syncing" };
      return { id: request_id, agent_id, status: "pending" };
    },
  );
  const { client } = setup();
  await waitFor(() =>
    expect(
      screen.getByRole("button", { name: en.plaza.lifecycle.sync_now }),
    ).toBeEnabled(),
  );
  fireEvent.click(
    screen.getByRole("button", { name: en.plaza.lifecycle.sync_now }),
  );
  await waitFor(() => expect(start).toHaveBeenCalledTimes(1));
  expect(screen.queryByText(en.plaza.lifecycle.synced)).not.toBeInTheDocument();
  await act(async () => {
    current = { ...state, status: "synced", confirmed_checksum: "new" };
    client.setQueryData(
      memorySyncOptions("owner", "ws", "agent").queryKey,
      memorySyncSchema.parse(current),
    );
  });
  expect(
    await screen.findByText(en.plaza.lifecycle.synced),
  ).toBeInTheDocument();
  await act(async () => {
    current = { ...state, desired_checksum: "newer" };
    client.setQueryData(
      memorySyncOptions("owner", "ws", "agent").queryKey,
      memorySyncSchema.parse(current),
    );
  });
  expect(
    await screen.findByText(en.plaza.lifecycle.saved_pending),
  ).toBeInTheDocument();
});
it("reuses the request identity after an ambiguous network error", async () => {
  status.mockResolvedValue(state);
  start
    .mockRejectedValueOnce(new Error("connection lost"))
    .mockImplementation(async ({ request_id, agent_id }) => ({
      id: request_id,
      agent_id,
      status: "pending",
    }));
  setup();
  await waitFor(() =>
    expect(
      screen.getByRole("button", { name: en.plaza.lifecycle.sync_now }),
    ).toBeEnabled(),
  );
  fireEvent.click(
    screen.getByRole("button", { name: en.plaza.lifecycle.sync_now }),
  );
  fireEvent.click(
    await screen.findByRole("button", { name: en.plaza.lifecycle.retry_sync }),
  );
  await waitFor(() => expect(start).toHaveBeenCalledTimes(2));
  expect(start.mock.calls[0]![0].request_id).toBe(
    start.mock.calls[1]![0].request_id,
  );
});
it("explains that the installed Workspace reader needs an upgrade", async () => {
  status.mockResolvedValue({
    ...state,
    status: "unsupported",
    supported: false,
    reason: "workspace_compose_upgrade_required",
  });
  setup();
  expect(await screen.findByText(en.plaza.lifecycle.compose_upgrade_hint)).toBeVisible();
  const sync = screen.getByRole("button", { name: en.plaza.lifecycle.sync_now });
  expect(sync).toBeDisabled();
  fireEvent.click(sync);
  expect(start).not.toHaveBeenCalled();
  expect(screen.queryByText(en.plaza.lifecycle.synced)).not.toBeInTheDocument();
});
it("shows the confirmed old snapshot read-only and routes editing to its original record", async () => {
  status.mockResolvedValue({
    ...state,
    entries: [
      ...state.entries,
      { ...state.entries[0]!, id: "another", title: "Another note", content: "Another body" },
    ],
  });
  const { navigate } = setup("files");
  const title = await screen.findByText("My experience");
  expect(screen.getByText("Another note")).toBeInTheDocument();
  expect(screen.queryByText("Previous body")).not.toBeInTheDocument();
  expect(screen.queryByText("Another body")).not.toBeInTheDocument();
  fireEvent.click(title);
  expect(await screen.findByText("Previous body")).toBeInTheDocument();
  expect(screen.queryByText("Another body")).not.toBeInTheDocument();
  expect(screen.getByText(en.plaza.lifecycle.local_stale)).toBeInTheDocument();
  expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  fireEvent.click(
    screen.getByRole("button", { name: en.plaza.lifecycle.edit_original }),
  );
  expect(navigate).toHaveBeenCalledWith("memory-private", "memory");
});
it("does not leave a stale synced badge visible after a refresh fails", async () => {
  status.mockResolvedValue({
    ...state,
    status: "synced",
    confirmed_checksum: "new",
  });
  const { client } = setup();
  await screen.findByText(en.plaza.lifecycle.synced);
  status.mockRejectedValue(new Error("offline"));
  await act(async () => {
    await client.invalidateQueries({
      queryKey: memorySyncOptions("owner", "ws", "agent").queryKey,
    });
  });
  await waitFor(() =>
    expect(
      screen.queryByText(en.plaza.lifecycle.synced),
    ).not.toBeInTheDocument(),
  );
  expect(screen.getByText(en.plaza.lifecycle.unconfirmed)).toBeInTheDocument();
  expect(
    screen.getByRole("button", { name: en.plaza.lifecycle.sync_now }),
  ).toBeDisabled();
});
it("rotates identity only after a definitive binding rejection and a new retry", async () => {
  status.mockResolvedValue(state);
  start
    .mockRejectedValueOnce(new Error("response lost"))
    .mockRejectedValueOnce(
      Object.assign(new Error("workspace_file_request_conflict"), {
        status: 409,
      }),
    )
    .mockImplementation(async ({ request_id, agent_id }) => ({
      id: request_id,
      agent_id,
      status: "pending",
    }));
  setup();
  await waitFor(() =>
    expect(
      screen.getByRole("button", { name: en.plaza.lifecycle.sync_now }),
    ).toBeEnabled(),
  );
  fireEvent.click(
    screen.getByRole("button", { name: en.plaza.lifecycle.sync_now }),
  );
  fireEvent.click(
    await screen.findByRole("button", { name: en.plaza.lifecycle.retry_sync }),
  );
  await waitFor(() => expect(start).toHaveBeenCalledTimes(2));
  await waitFor(() =>
    expect(
      screen.getByRole("button", { name: en.plaza.lifecycle.retry_sync }),
    ).toBeEnabled(),
  );
  expect(start.mock.calls[0]![0].request_id).toBe(
    start.mock.calls[1]![0].request_id,
  );
  fireEvent.click(
    screen.getByRole("button", { name: en.plaza.lifecycle.retry_sync }),
  );
  await waitFor(() => expect(start).toHaveBeenCalledTimes(3));
  expect(start.mock.calls[2]![0].request_id).not.toBe(
    start.mock.calls[1]![0].request_id,
  );
});
it("fetches full bodies only for the files view and a changed confirmed receipt", async () => {
  let current = { ...state };
  status.mockImplementation(
    async (includeEntries) => ({
      ...current,
      entries: includeEntries ? current.entries : [],
    }),
  );
  const { client } = setup("files");
  fireEvent.click(await screen.findByText("My experience"));
  await screen.findByText("Previous body");
  const bodyRequests = () =>
    status.mock.calls.filter(([includeEntries]) => includeEntries).length;
  expect(bodyRequests()).toBe(1);
  current = { ...current, desired_checksum: "another edit" };
  await act(async () => {
    await client.invalidateQueries({
      queryKey: memorySyncOptions("owner", "ws", "agent").queryKey,
    });
  });
  expect(bodyRequests()).toBe(1);
  current = {
    ...current,
    confirmed_checksum: "next receipt",
    entries: [
      { ...state.entries[0]!, title: "Confirmed next note", content: "Confirmed next body" },
    ],
  };
  await act(async () => {
    await client.invalidateQueries({
      queryKey: memorySyncOptions("owner", "ws", "agent").queryKey,
    });
  });
  fireEvent.click(await screen.findByText("Confirmed next note"));
  await screen.findByText("Confirmed next body");
  expect(bodyRequests()).toBe(2);
});
it("distinguishes a confirmed empty library from a missing receipt", async () => {
  status.mockResolvedValue({...state,status:"synced",confirmed_checksum:"new",entries:[]});
  setup("files");
  expect(await screen.findByText(en.plaza.lifecycle.empty_copy)).toBeInTheDocument();
  expect(screen.queryByText(en.plaza.lifecycle.no_receipt)).not.toBeInTheDocument();
});
