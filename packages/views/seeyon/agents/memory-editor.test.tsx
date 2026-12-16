import { afterEach, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  agentMemorySchema,
  type AgentMemory,
  type MemoryScope,
} from "@multica/core/seeyon/agents";
import { ApiError } from "@multica/core/api";
import en from "../../locales/en/agents.json";
import { DeleteMemory, MemoryEditor } from "./memory-editor";
vi.mock("../../i18n", () => ({
  useT: () => ({ t: (select: (value: typeof en) => string) => select(en) }),
}));
vi.mock("@multica/core/projects/queries", () => ({
  projectListOptions: () => ({
    queryKey: ["test-memory-projects"],
    queryFn: async () => [{ id: "project", title: "Multica" }],
  }),
}));
const request = vi.hoisted(() => vi.fn<(path: string, init?: RequestInit) => Promise<unknown>>());
vi.mock("@multica/core/api", async (original) => ({
  ...await original<typeof import("@multica/core/api")>(),
  api: { requestJSON: request },
}));
const create = vi.fn();
const update = vi.fn();
const remove = vi.fn();
const base = "/api/seeyon/agents/memory";
const wireEntry = {
  id: "memory",
  kind: "experience",
  title: "Build recovery",
  summary: "Avoid repeating a failed build",
  content: "Verify the lockfile before installing.",
  category: "Build",
  tags: ["pnpm"],
  project_id: "",
  task_type: "",
  load_mode: "matched",
  status: "active",
  scope: "listing",
  listing_id: "listing",
  agent_id: "",
  source_type: "distilled",
  source_task_id: "",
  updated_at: "2026-11-10T00:00:00Z",
  updated_by: "author",
  checksum: "first",
  can_edit: true,
};
const entry = agentMemorySchema.parse(wireEntry);
const clients: QueryClient[] = [];
function setup(content: ReactNode) {
  request.mockImplementation(async (path, init) => {
    const body = JSON.parse(String(init?.body));
    expect(new Headers(init?.headers).get("X-Workspace-ID")).toBe("workspace");
    if (path === base && init?.method === "POST") return create(body);
    if (path === `${base}/memory` && init?.method === "PATCH") return update(body);
    if (path === `${base}/memory` && init?.method === "DELETE") return remove(body);
    throw new Error(`Unexpected request: ${path}`);
  });
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  clients.push(client);
  return render(
    <QueryClientProvider client={client}>{content}</QueryClientProvider>,
  );
}

function setupEditor(
  scope: MemoryScope = { listingId: "listing" },
  entry?: AgentMemory,
  onSaved = vi.fn(),
) {
  return setup(
    <MemoryEditor
      userId="user"
      wsId="workspace"
      scope={scope}
      entry={entry}
      onSaved={onSaved}
      onClose={vi.fn()}
    />,
  );
}

afterEach(() => {
  cleanup();
  clients.forEach((c) => c.clear());
  clients.length = 0;
  vi.resetAllMocks();
});

it("creates private experience with structured scope and normalized tags", async () => {
  create.mockResolvedValue({ ...wireEntry, scope: "agent", agent_id: "installed" });
  setupEditor({ agentId: "installed" });
  expect(screen.getByLabelText("Loading")).toHaveValue("on_demand");
  expect(
    screen.getByText(en.plaza.memory_manager.private_impact),
  ).toBeVisible();
  fireEvent.change(screen.getByLabelText("Title"), {
    target: { value: "Runtime recovery" },
  });
  fireEvent.change(screen.getByLabelText("Content"), {
    target: { value: "Check the lease before retrying." },
  });
  fireEvent.click(screen.getByText(en.plaza.memory_import.more));
  await screen.findByRole("option", { name: "Multica" });
  fireEvent.change(screen.getByLabelText("Project"), {
    target: { value: "project" },
  });
  fireEvent.change(screen.getByLabelText("Task type"), {
    target: { value: "issue" },
  });
  fireEvent.change(screen.getByLabelText("Tags"), {
    target: { value: "runtime， lease, runtime" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
  await waitFor(() =>
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({
        agent_id: "installed",
        kind: "experience",
        project_id: "project",
        task_type: "issue",
        tags: ["runtime", "lease"],
        load_mode: "on_demand",
        request_id: expect.any(String),
      }),
    ),
  );
});

function fillNewMemory(content: string) {
  fireEvent.change(screen.getByLabelText("Title"), {
    target: { value: "Runtime recovery" },
  });
  fireEvent.change(screen.getByLabelText("Content"), {
    target: { value: content },
  });
}

it.each([
  new TypeError("Connection lost"),
  new ApiError("Request timeout", 408, "Request Timeout"),
  new ApiError("Rate limited", 429, "Too Many Requests"),
  new ApiError("Proxy error", 502, "Bad Gateway"),
])("replays the same creation ID when the response is uncertain (%s)", async (failure) => {
  const saved = new Map<string, typeof wireEntry>();
  create.mockImplementation(async (body: { request_id: string }) => {
    const existing = saved.get(body.request_id);
    if (existing) return existing;
    saved.set(body.request_id, wireEntry);
    throw failure;
  });
  const onSaved = vi.fn();
  setupEditor({ listingId: "listing" }, undefined, onSaved);
  fillNewMemory("Read the current lease before retrying.");
  const submit = screen.getByRole("button", { name: "Save changes" });
  fireEvent.click(submit);
  expect(await screen.findByRole("alert")).toHaveTextContent(
    en.plaza.memory_manager.failed,
  );
  fireEvent.click(submit);
  await waitFor(() => expect(onSaved).toHaveBeenCalledWith(wireEntry.id));
  expect(create.mock.calls).toHaveLength(2);
  expect(create.mock.calls[1]).toEqual(create.mock.calls[0]);
  expect(saved.size).toBe(1);
});

it("creates a new request identity for a changed draft and a separate creation", async () => {
  create
    .mockRejectedValueOnce(new ApiError("invalid_memory", 400, "Bad Request"))
    .mockResolvedValue(wireEntry);
  const first = vi.fn();
  const editor = setupEditor({ listingId: "listing" }, undefined, first);
  fillNewMemory("Original draft");
  fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
  await screen.findByRole("alert");
  expect(screen.getByLabelText("Content")).toHaveValue("Original draft");
  fillNewMemory("Changed draft");
  fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
  await waitFor(() => expect(first).toHaveBeenCalledWith(wireEntry.id));
  editor.unmount();
  const second = vi.fn();
  setupEditor({ listingId: "listing" }, undefined, second);
  fillNewMemory("Changed draft");
  fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
  await waitFor(() => expect(second).toHaveBeenCalledWith(wireEntry.id));
  expect(new Set(create.mock.calls.map(([body]) => body.request_id)).size).toBe(3);
});

it("reuses the original identity after returning to a previously submitted draft", async () => {
  create
    .mockRejectedValueOnce(new TypeError("Response lost after saving"))
    .mockRejectedValueOnce(new TypeError("Connection failed before saving"))
    .mockResolvedValueOnce(wireEntry);
  const onSaved = vi.fn();
  setupEditor({ listingId: "listing" }, undefined, onSaved);
  const submit = screen.getByRole("button", { name: "Save changes" });
  for (const content of ["Original draft", "Different draft"]) {
    fillNewMemory(content);
    fireEvent.click(submit);
    await screen.findByText(en.plaza.memory_manager.failed);
  }
  fillNewMemory("Original draft");
  fireEvent.click(submit);
  await waitFor(() => expect(onSaved).toHaveBeenCalledWith(wireEntry.id));
  expect(create.mock.calls[1]![0].request_id).not.toBe(create.mock.calls[0]![0].request_id);
  expect(create.mock.calls[2]).toEqual(create.mock.calls[0]);
});

it.each(["memory_request_conflict", "memory_import_removed"])(
  "keeps the draft and allows a new intent after %s",
  async (code) => {
    create
      .mockRejectedValueOnce(new TypeError("Response lost"))
      .mockRejectedValueOnce(new ApiError(code, 409, "Conflict", { code }))
      .mockResolvedValueOnce(wireEntry);
    const onSaved = vi.fn();
    setupEditor({ listingId: "listing" }, undefined, onSaved);
    fillNewMemory("Previous draft");
    const submit = screen.getByRole("button", { name: "Save changes" });
    fireEvent.click(submit);
    await screen.findByText(en.plaza.memory_manager.failed);
    fireEvent.click(submit);
    await screen.findByText(en.plaza.memory_manager.create_conflict);
    expect(submit).toBeDisabled();
    expect(screen.getByLabelText("Content")).toHaveValue("Previous draft");
    expect(create.mock.calls[1]).toEqual(create.mock.calls[0]);

    fillNewMemory("Revised draft");
    expect(submit).toBeEnabled();
    fireEvent.click(submit);
    await waitFor(() => expect(onSaved).toHaveBeenCalledWith(wireEntry.id));
    expect(create.mock.calls[2]![0].request_id).not.toBe(create.mock.calls[0]![0].request_id);
  },
);

it("defaults new public rules to always loading and explains live installation updates", async () => {
  setupEditor();
  expect(screen.getByText(en.plaza.memory_manager.public_impact)).toBeVisible();
  fireEvent.click(screen.getByText(en.plaza.memory_import.more));
  fireEvent.change(screen.getByLabelText("Type"), {
    target: { value: "rule" },
  });
  expect(screen.getByLabelText("Loading")).toHaveValue("always");
  fireEvent.change(screen.getByLabelText("Loading"), {
    target: { value: "matched" },
  });
  expect(screen.getByText(en.plaza.memory_manager.matched_hint)).toBeVisible();
});

it("allows 160 supplementary Unicode characters and rejects 161 without truncation", async () => {
  create.mockResolvedValue(wireEntry);
  setupEditor();
  const title = "🧠".repeat(161);
  fireEvent.change(screen.getByLabelText("Title"), {
    target: { value: title },
  });
  fireEvent.change(screen.getByLabelText("Content"), {
    target: { value: "Verified method" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
  expect(await screen.findByRole("alert")).toHaveTextContent(
    en.plaza.memory_manager.metadata_too_long,
  );
  expect(screen.getByLabelText("Title")).toHaveValue(title);
  expect(create).not.toHaveBeenCalled();
  fireEvent.change(screen.getByLabelText("Title"), {
    target: { value: "🧠".repeat(160) },
  });
  fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
  await waitFor(() =>
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({ listing_id: "listing", title: "🧠".repeat(160) }),
    ),
  );
});

it("keeps a legacy personal rule's type visible and unchanged while editing its content", async () => {
  const legacy = {
    ...entry,
    scope: "agent",
    agentId: "installed",
    kind: "rule",
    loadMode: "always",
  };
  update.mockResolvedValue({ ...wireEntry, scope: "agent", agent_id: "installed", kind: "rule", load_mode: "always" });
  setupEditor({ agentId: "installed" }, legacy);
  expect(screen.getByLabelText("Type")).toHaveValue("rule");
  expect(screen.getByLabelText("Type")).toBeDisabled();
  fireEvent.change(screen.getByLabelText("Content"), {
    target: { value: "Updated existing guidance" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
  await waitFor(() =>
    expect(update).toHaveBeenCalledWith(
      expect.objectContaining({
        checksum: "first",
        kind: "rule",
        content: "Updated existing guidance",
      }),
    ),
  );
});

it("preserves deletion confirmation and disables retry on conflict", async () => {
  remove.mockRejectedValue(new ApiError("memory_conflict", 409, "Conflict"));
  setup(<DeleteMemory entry={entry} userId="user" wsId="workspace" />);
  fireEvent.click(screen.getByRole("button", { name: "Delete" }));
  const dialog = screen.getByRole("alertdialog");
  expect(remove).not.toHaveBeenCalled();
  fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
  await waitFor(() =>
    expect(remove).toHaveBeenCalledWith({ checksum: "first" }),
  );
  expect(await within(dialog).findByRole("alert")).toHaveTextContent(
    en.plaza.memory_manager.conflict,
  );
  expect(within(dialog).getByRole("button", { name: "Delete" })).toBeDisabled();
});

it("keeps title and body visible while preserving advanced fields behind disclosure", async () => {
  setupEditor({ listingId: "listing" }, entry);
  expect(screen.getByLabelText("Title")).toBeVisible();
  expect(screen.getByLabelText("Content")).toBeVisible();
  expect(screen.getByLabelText("Loading")).not.toBeVisible();
  fireEvent.click(screen.getByText(en.plaza.memory_import.more));
  expect(screen.getByLabelText("Loading")).toBeVisible();
  expect(screen.getByLabelText("Loading")).toHaveValue("matched");
});

it("edits an uploaded card with only title and content visible", async () => {
  const upload = {
    ...wireEntry,
    scope: "agent",
    listing_id: "",
    agent_id: "installed",
    source_type: "upload",
    source_evidence: "Original evidence remains in its source record.",
    load_mode: "on_demand",
  };
  update.mockResolvedValue(upload);
  setupEditor({ agentId: "installed" }, agentMemorySchema.parse(upload));
  expect(screen.getByLabelText("Title")).toHaveValue(upload.title);
  expect(screen.getByLabelText("Content")).toHaveValue(upload.content);
  expect(screen.queryByLabelText(en.plaza.memory_manager.field_summary)).not.toBeInTheDocument();
  expect(screen.queryByLabelText(en.plaza.memory_manager.field_loading)).not.toBeInTheDocument();
  fireEvent.change(screen.getByLabelText("Content"), { target: { value: "Keep the source context." } });
  fireEvent.click(screen.getByRole("button", { name: en.plaza.memory_manager.save }));
  await waitFor(() => expect(update).toHaveBeenCalledWith(expect.objectContaining({
    content: "Keep the source context.",
    summary: upload.summary,
    load_mode: "on_demand",
  })));
});
