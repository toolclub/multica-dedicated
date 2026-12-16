import { afterEach, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiError } from "@multica/core/api";
import en from "../../locales/en/agents.json";
import { MemoryDocumentImport } from "./memory-document-import";

vi.mock("../../i18n", () => ({ useT: () => ({ t: (select: (value: typeof en) => string) => select(en) }) }));
const clients: QueryClient[] = [];
const entry = { id: "saved", title: "first", content: "original body", kind: "experience", scope: "agent", agent_id: "agent", checksum: "saved-checksum" };
const request = vi.hoisted(() => vi.fn<(path: string, init?: RequestInit) => Promise<unknown>>());
vi.mock("@multica/core/api", async (original) => ({
  ...await original<typeof import("@multica/core/api")>(),
  api: { requestJSON: request },
}));
const list = vi.fn();
const create = vi.fn();
const base = "/api/seeyon/agents/memory";
function file(name: string, body = "original body") {
  const data = new File([body], name, { type: "text/plain" });
  Object.defineProperty(data, "arrayBuffer", { value: async () => new TextEncoder().encode(body).buffer });
  return data;
}
function setup(existingTitles: string[] = []) {
  request.mockImplementation(async (path, init) => {
    if (path === `${base}?agent_id=agent`) return list();
    if (path === base && init?.method === "POST" &&
        new Headers(init.headers).get("X-Workspace-ID") === "workspace")
      return create(JSON.parse(String(init.body)));
    throw new Error(`Unexpected request: ${path}`);
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  clients.push(client);
  const ui = render(<QueryClientProvider client={client}><MemoryDocumentImport userId="user" wsId="workspace" scope={{ agentId: "agent" }} existingTitles={existingTitles} /></QueryClientProvider>);
  fireEvent.click(screen.getByRole("button", { name: en.plaza.memory_import.upload }));
  return ui;
}
async function choose(files: File[]) {
  fireEvent.change(screen.getByLabelText(en.plaza.memory_import.choose), { target: { files } });
  await waitFor(() => expect(screen.getAllByRole("checkbox").length).toBeGreaterThan(0));
  await waitFor(() => expect(screen.getByLabelText(en.plaza.memory_import.choose)).toBeEnabled());
}
afterEach(async () => { await waitFor(() => expect(clients.every((client) => client.isMutating() === 0)).toBe(true)); cleanup(); clients.forEach((client) => client.clear()); clients.length = 0; vi.resetAllMocks(); });

it("previews original documents and imports only explicitly selected entries into the exact scope", async () => {
  create.mockResolvedValue(entry);
  list.mockResolvedValue({ items: [], can_manage: true });
  setup(["first"]);
  await choose([file("first.md"), file("second.txt"), file("plugin.skill")]);
  expect(screen.getByText(en.plaza.memory_import.private_target)).toBeVisible();
  expect(screen.getByText(en.plaza.memory_import.duplicate_title)).toBeVisible();
  expect(screen.getByRole("checkbox", { name: "first first.md" })).not.toBeChecked();
  expect(screen.getByText(/plugin.skill:/)).toHaveTextContent(en.plaza.memory_import.unsupported);
  fireEvent.click(screen.getAllByText(en.plaza.memory_import.preview)[1]!);
  expect(screen.getAllByText("original body")[1]).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: en.plaza.memory_import.confirm }));
  await waitFor(() => expect(create).toHaveBeenCalledTimes(1));
  expect(create).toHaveBeenCalledWith(expect.objectContaining({ agent_id: "agent", title: "second", content: "original body", kind: "experience", load_mode: "on_demand", request_id: expect.any(String) }));
});

it("retries a definitive failed item without repeating successful creates", async () => {
  list.mockImplementation(async () => ({ items: [], can_manage: true }));
  create
    .mockResolvedValueOnce(entry)
    .mockRejectedValueOnce(Object.assign(new Error("quota"), { status: 400 }))
    .mockResolvedValueOnce({ ...entry, id: "second", title: "second" });
  setup();
  await choose([file("first.md"), file("second.md")]);
  fireEvent.click(screen.getByRole("button", { name: en.plaza.memory_import.confirm }));
  expect(await screen.findByText(en.plaza.memory_import.failed)).toBeVisible();
  await waitFor(() => expect(screen.getByRole("button", { name: en.plaza.memory_import.confirm })).toBeEnabled());
  fireEvent.click(screen.getByRole("button", { name: en.plaza.memory_import.confirm }));
  await waitFor(() => expect(create).toHaveBeenCalledTimes(3));
  expect(create.mock.calls.map((args) => args[0].title)).toEqual(["first", "second", "second"]);
});

it.each(["not saved", "saved", "edited after save"])("retries the same request after disconnect (%s)", async (outcome) => {
  const persisted = new Map<string, typeof entry>();
  list.mockImplementation(async () => ({ items: [...persisted.values()], can_manage: true }));
  create.mockImplementation(async ({ request_id: requestId }: { request_id: string }) => {
    if (!requestId) throw new Error("Expected an import request ID");
    if (create.mock.calls.length === 1) {
      if (outcome !== "not saved") {
        const memory = outcome === "edited after save"
          ? { ...entry, content: "Edited after saving" } : entry;
        persisted.set(requestId, memory);
      }
      throw new Error("connection lost");
    }
    const prior = persisted.get(requestId);
    if (prior) return prior;
    persisted.set(requestId, entry);
    return entry;
  });
  setup();
  await choose([file("first.md")]);
  fireEvent.click(screen.getByRole("button", { name: en.plaza.memory_import.confirm }));
  expect(await screen.findByText(en.plaza.memory_import.uncertain)).toBeVisible();
  expect(screen.getByRole("button", { name: en.plaza.memory_import.confirm })).toBeDisabled();
  expect(create).toHaveBeenCalledTimes(1);
  await waitFor(() => expect(screen.getByRole("button", { name: en.plaza.memory_import.retry_unconfirmed })).toBeEnabled());
  fireEvent.click(screen.getByRole("button", { name: en.plaza.memory_import.retry_unconfirmed }));
  expect(await screen.findByText(en.plaza.memory_import.saved)).toBeVisible();
  expect(create).toHaveBeenCalledTimes(2);
  expect(create.mock.calls[1]).toEqual(create.mock.calls[0]);
  expect(persisted.size).toBe(1);
});

it("retires a deleted import without reviving it and allows its preview to be removed", async () => {
  list.mockImplementation(async () => ({ items: [], can_manage: true }));
  create
    .mockRejectedValueOnce(new Error("connection lost"))
    .mockRejectedValueOnce(new ApiError("removed", 409, "Conflict", { code: "memory_import_removed" }));
  setup();
  await choose([file("first.md")]);
  fireEvent.click(screen.getByRole("button", { name: en.plaza.memory_import.confirm }));
  const retry = await screen.findByRole("button", { name: en.plaza.memory_import.retry_unconfirmed });
  await waitFor(() => expect(retry).toBeEnabled());
  fireEvent.click(retry);
  expect(await screen.findByText(en.plaza.memory_import.import_removed)).toBeVisible();
  expect(screen.queryByRole("button", { name: en.plaza.memory_import.retry_unconfirmed })).not.toBeInTheDocument();
  const remove = screen.getByRole("button", { name: en.plaza.memory_import.remove_from_batch });
  await waitFor(() => expect(remove).toBeEnabled());
  fireEvent.click(remove);
  expect(screen.queryByText("first.md")).not.toBeInTheDocument();
  expect(create).toHaveBeenCalledTimes(2);
});

it("checks revoked management permission before creating any item", async () => {
  let complete!: (value: unknown) => void;
  list.mockImplementation(() => new Promise((resolve) => { complete = resolve; }));
  setup();
  await choose([file("first.md")]);
  const confirm = screen.getByRole("button", { name: en.plaza.memory_import.confirm });
  fireEvent.click(confirm);
  try {
    await waitFor(() => expect(confirm).toHaveAttribute("aria-busy", "true"));
    expect(confirm).toBeDisabled();
    fireEvent.click(confirm);
    expect(list).toHaveBeenCalledTimes(1);
  } finally {
    complete({ items: [], can_manage: false });
  }
  expect(await screen.findByText(en.plaza.memory_import.check_failed)).toBeVisible();
  expect(confirm).toHaveAttribute("aria-busy", "false");
  expect(create).not.toHaveBeenCalled();
});

it("stops a batch after the current request when its scope unmounts", async () => {
  list.mockResolvedValue({ items: [], can_manage: true });
  let complete!: (value: typeof entry) => void;
  create.mockImplementation(() => new Promise((resolve) => { complete = resolve; }));
  const ui = setup();
  await choose([file("first.md"), file("second.md")]);
  fireEvent.click(screen.getByRole("button", { name: en.plaza.memory_import.confirm }));
  await waitFor(() => expect(create).toHaveBeenCalledTimes(1));
  ui.unmount();
  complete(entry);
  await waitFor(() => expect(clients[0]?.isMutating()).toBe(0));
  expect(create).toHaveBeenCalledTimes(1);
});

it("clears completed previews without deleting saved memories", async () => {
  list.mockResolvedValue({ items: [], can_manage: true });
  create.mockResolvedValue(entry);
  setup();
  await choose([file("first.md")]);
  fireEvent.click(screen.getByRole("button", { name: en.plaza.memory_import.confirm }));
  const clear = await screen.findByRole("button", { name: en.plaza.memory_import.clear_completed });
  await waitFor(() => expect(clear).toBeEnabled());
  fireEvent.click(clear);
  expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
  expect(request.mock.calls.some(([, init]) => init?.method === "DELETE")).toBe(false);
  await choose([file("second.md")]);
  expect(screen.getByRole("checkbox", { name: "second second.md" })).toBeChecked();
});
