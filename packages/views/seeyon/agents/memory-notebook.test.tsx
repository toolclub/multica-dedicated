import { afterEach, expect, it, vi } from "vitest";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  agentMemoryApi,
  agentMemoryOptions,
  type AgentMemory,
} from "@multica/core/seeyon/agents";
import { MemoryNotebook } from "./memory-notebook";
import en from "../../locales/en/agents.json";
vi.mock("../../i18n", () => ({
  useT: () => ({ t: (fn: (v: typeof en) => string) => fn(en) }),
}));
vi.mock("../../rich-content", () => ({
  RichContent: ({ content }: { content: string }) => <div>{content}</div>,
}));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({ agentPlaza: () => "/ws/agents/plaza" }),
}));
vi.mock("../../navigation", () => ({
  AppLink: ({
    href,
    children,
  }: {
    href: string;
    children: React.ReactNode;
  }) => <a href={href}>{children}</a>,
}));
vi.mock("@multica/core/projects/queries", () => ({
  projectListOptions: () => ({
    queryKey: ["projects"],
    queryFn: async () => [],
  }),
}));
vi.mock("./memory-changes", () => ({ MemoryChanges: () => null }));
const memory: AgentMemory = {
  id: "private",
  kind: "experience",
  scope: "agent",
  agentId: "agent",
  listingId: "",
  title: "Original experience",
  summary: "",
  content: "old content",
  checksum: "v1",
  canEdit: true,
  category: "",
  tags: [],
  projectId: "",
  taskType: "",
  loadMode: "on_demand",
  status: "active",
  sourceType: "manual",
  sourceTaskId: "",
  updatedAt: "",
  updatedBy: "",
};
const clients: QueryClient[] = [];
function setup(
  origin: "public" | "personal",
  options?: { initialMemoryId?: string; cached?: AgentMemory[] },
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  clients.push(client);
  if (options?.cached)
    client.setQueryData(
      agentMemoryOptions("owner", "ws", { agentId: "agent" }).queryKey,
      { canManage: true, items: options.cached },
    );
  const onDirtyChange = vi.fn();
  render(
    <QueryClientProvider client={client}>
      <MemoryNotebook
        {...{ origin, onDirtyChange }}
        initialMemoryId={options?.initialMemoryId}
        userId="owner"
        wsId="ws"
        scope={{ agentId: "agent" }}
      />
    </QueryClientProvider>,
  );
  return { client, onDirtyChange };
}
afterEach(() => {
  cleanup();
  clients.splice(0).forEach((c) => c.clear());
  vi.restoreAllMocks();
});
async function openEditor() {
  fireEvent.click(await screen.findByText(memory.title));
  fireEvent.click(
    await screen.findByRole("button", { name: en.plaza.memory_manager.edit }),
  );
}

it("renders only the bodies of open records", async () => {
  vi.spyOn(agentMemoryApi, "list").mockResolvedValue({
    canManage: true,
    items: [
      memory,
      { ...memory, id: "other", title: "Other note", content: "Other body" },
    ],
  });
  setup("personal");
  const title = await screen.findByText(memory.title);
  expect(screen.getByText("Other note")).toBeInTheDocument();
  expect(screen.queryByText(memory.content)).not.toBeInTheDocument();
  expect(screen.queryByText("Other body")).not.toBeInTheDocument();
  fireEvent.click(title);
  expect(await screen.findByText(memory.content)).toBeVisible();
  expect(screen.queryByText("Other body")).not.toBeInTheDocument();
  fireEvent.click(title);
  await waitFor(() => expect(screen.queryByText(memory.content)).not.toBeInTheDocument());
});

it("keeps publisher content read-only in the installed Agent even when the owner is its publisher", async () => {
  vi.spyOn(agentMemoryApi, "list").mockResolvedValue({
    canManage: true,
    items: [
      memory,
      {
        ...memory,
        id: "public",
        scope: "listing",
        title: "Public rule",
        kind: "rule",
        listingId: "listing",
        canEdit: true,
      },
    ],
  });
  setup("public");
  fireEvent.click(await screen.findByText("Public rule"));
  await screen.findByText(en.plaza.memory_manager.publisher_only);
  expect(screen.queryByText("Original experience")).not.toBeInTheDocument();
  expect(
    screen.queryByRole("button", { name: en.plaza.memory_manager.add }),
  ).not.toBeInTheDocument();
  expect(
    screen.queryByRole("button", { name: en.plaza.memory_manager.edit }),
  ).not.toBeInTheDocument();
  expect(
    screen.getByRole("link", { name: /View public records/ }),
  ).toHaveAttribute("href", "/ws/agents/plaza?memory=listing");
});
it("edits in the detail pane, keeps an unsaved draft on cancel, and reports saved only after server acceptance", async () => {
  vi.spyOn(agentMemoryApi, "list").mockResolvedValue({
    canManage: true,
    items: [memory],
  });
  let accept!: (value: AgentMemory) => void;
  vi.spyOn(agentMemoryApi, "update").mockImplementation(
    () =>
      new Promise((resolve) => {
        accept = resolve;
      }),
  );
  const { onDirtyChange } = setup("personal");
  await openEditor();
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  fireEvent.change(
    await screen.findByLabelText(en.plaza.memory_manager.field_content),
    { target: { value: "new content" } },
  );
  await waitFor(() => expect(onDirtyChange).toHaveBeenCalledWith(true));
  fireEvent.click(
    screen.getByRole("button", { name: en.plaza.memory_manager.cancel }),
  );
  fireEvent.click(
    await screen.findByRole("button", {
      name: en.plaza.memory_import.keep_editing,
    }),
  );
  expect(
    screen.getByLabelText(en.plaza.memory_manager.field_content),
  ).toHaveValue("new content");
  fireEvent.click(
    screen.getByRole("button", { name: en.plaza.memory_manager.save }),
  );
  await waitFor(() =>
    expect(agentMemoryApi.update).toHaveBeenCalledWith(
      "ws",
      "private",
      "v1",
      expect.objectContaining({ content: "new content" }),
    ),
  );
  expect(
    screen.queryByText(en.plaza.lifecycle.saved_source),
  ).not.toBeInTheDocument();
  vi.mocked(agentMemoryApi.list).mockResolvedValue({
    canManage: true,
    items: [{ ...memory, content: "new content", checksum: "v2" }],
  });
  await act(async () =>
    accept({ ...memory, content: "new content", checksum: "v2" }),
  );
  expect(
    await screen.findByText(en.plaza.lifecycle.saved_source),
  ).toBeInTheDocument();
  expect(screen.getByText("new content")).toBeVisible();
  expect(
    screen.queryByRole("textbox", {
      name: en.plaza.memory_manager.field_content,
    }),
  ).not.toBeInTheDocument();
});
it("retains an editing snapshot when another session deletes the source", async () => {
  vi.spyOn(agentMemoryApi, "list").mockResolvedValue({
    canManage: true,
    items: [memory],
  });
  vi.spyOn(agentMemoryApi, "update").mockRejectedValue(
    Object.assign(new Error("memory_not_found"), { status: 404 }),
  );
  const { client } = setup("personal");
  await openEditor();
  fireEvent.change(
    await screen.findByLabelText(en.plaza.memory_manager.field_content),
    { target: { value: "keep this draft" } },
  );
  vi.mocked(agentMemoryApi.list).mockResolvedValue({
    canManage: true,
    items: [],
  });
  await act(async () => {
    await client.invalidateQueries();
  });
  expect(
    screen.getByLabelText(en.plaza.memory_manager.field_content),
  ).toHaveValue("keep this draft");
  fireEvent.click(
    screen.getByRole("button", { name: en.plaza.memory_manager.save }),
  );
  expect(
    await screen.findByText(en.plaza.lifecycle.source_unavailable),
  ).toBeInTheDocument();
  expect(
    screen.getByLabelText(en.plaza.memory_manager.field_content),
  ).toHaveValue("keep this draft");
  expect(agentMemoryApi.update).toHaveBeenCalledWith(
    "ws",
    "private",
    "v1",
    expect.objectContaining({ content: "keep this draft" }),
  );
});
it("retains a draft on concurrent update and reopens the current checksum after conflict", async () => {
  const latest = { ...memory, content: "remote revision", checksum: "v2" };
  vi.spyOn(agentMemoryApi, "list").mockResolvedValue({
    canManage: true,
    items: [memory],
  });
  vi.spyOn(agentMemoryApi, "update")
    .mockRejectedValueOnce(
      Object.assign(new Error("memory_conflict"), { status: 409 }),
    )
    .mockResolvedValueOnce({
      ...latest,
      content: "resolved revision",
      checksum: "v3",
    });
  const { client } = setup("personal");
  await openEditor();
  fireEvent.change(
    await screen.findByLabelText(en.plaza.memory_manager.field_content),
    { target: { value: "local draft" } },
  );
  vi.mocked(agentMemoryApi.list).mockResolvedValue({
    canManage: true,
    items: [latest],
  });
  await act(async () => {
    await client.invalidateQueries();
  });
  expect(
    screen.getByLabelText(en.plaza.memory_manager.field_content),
  ).toHaveValue("local draft");
  fireEvent.click(
    screen.getByRole("button", { name: en.plaza.memory_manager.save }),
  );
  await screen.findByText(en.plaza.memory_manager.conflict);
  fireEvent.click(
    screen.getByRole("button", { name: en.plaza.memory_manager.cancel }),
  );
  fireEvent.click(
    await screen.findByRole("button", { name: en.plaza.memory_import.discard }),
  );
  await openEditor();
  expect(
    await screen.findByLabelText(en.plaza.memory_manager.field_content),
  ).toHaveValue("remote revision");
  fireEvent.change(
    await screen.findByLabelText(en.plaza.memory_manager.field_content),
    { target: { value: "resolved revision" } },
  );
  fireEvent.click(
    screen.getByRole("button", { name: en.plaza.memory_manager.save }),
  );
  await screen.findByText(en.plaza.lifecycle.saved_source);
  expect(vi.mocked(agentMemoryApi.update).mock.calls[1]).toEqual([
    "ws",
    "private",
    "v2",
    expect.objectContaining({ content: "resolved revision" }),
  ]);
});
it("opens Edit original from cached A only after freshly reading canonical B", async () => {
  const latest = { ...memory, content: "canonical B", checksum: "v2" };
  let complete!: (value: { canManage: boolean; items: AgentMemory[] }) => void;
  vi.spyOn(agentMemoryApi, "list").mockImplementation(
    () =>
      new Promise((resolve) => {
        complete = resolve;
      }),
  );
  vi.spyOn(agentMemoryApi, "update").mockResolvedValue({
    ...latest,
    content: "edited B",
    checksum: "v3",
  });
  setup("personal", { initialMemoryId: memory.id, cached: [memory] });
  expect(
    screen.queryByRole("textbox", {
      name: en.plaza.memory_manager.field_content,
    }),
  ).not.toBeInTheDocument();
  await waitFor(() => expect(agentMemoryApi.list).toHaveBeenCalled());
  vi.mocked(agentMemoryApi.list).mockResolvedValue({
    canManage: true,
    items: [latest],
  });
  await act(async () => complete({ canManage: true, items: [latest] }));
  expect(
    await screen.findByLabelText(en.plaza.memory_manager.field_content),
  ).toHaveValue("canonical B");
  fireEvent.change(
    screen.getByLabelText(en.plaza.memory_manager.field_content),
    { target: { value: "edited B" } },
  );
  fireEvent.click(
    screen.getByRole("button", { name: en.plaza.memory_manager.save }),
  );
  await waitFor(() =>
    expect(agentMemoryApi.update).toHaveBeenCalledWith(
      "ws",
      memory.id,
      "v2",
      expect.objectContaining({ content: "edited B" }),
    ),
  );
});
it("does not expose cached A as editable when the canonical read fails and can retry to B", async () => {
  vi.spyOn(agentMemoryApi, "list").mockRejectedValue(new Error("offline"));
  setup("personal", { initialMemoryId: memory.id, cached: [memory] });
  await screen.findByRole("alert");
  expect(
    screen.queryByRole("textbox", {
      name: en.plaza.memory_manager.field_content,
    }),
  ).not.toBeInTheDocument();
  expect(
    screen.queryByRole("button", { name: en.plaza.memory_manager.save }),
  ).not.toBeInTheDocument();
  vi.mocked(agentMemoryApi.list).mockResolvedValue({
    canManage: true,
    items: [{ ...memory, content: "canonical B", checksum: "v2" }],
  });
  fireEvent.click(screen.getByRole("button", { name: en.plaza.retry }));
  expect(
    await screen.findByLabelText(en.plaza.memory_manager.field_content),
  ).toHaveValue("canonical B");
});
it("refreshes cached list entries before an ordinary edit as well", async () => {
  vi.spyOn(agentMemoryApi, "list").mockResolvedValue({
    canManage: true,
    items: [{ ...memory, content: "fresh list edit", checksum: "v2" }],
  });
  setup("personal", { cached: [memory] });
  await openEditor();
  expect(
    await screen.findByLabelText(en.plaza.memory_manager.field_content),
  ).toHaveValue("fresh list edit");
});

it("enables and disables uploaded cards directly while keeping edit focused on title and content", async () => {
  const pendingUpload: AgentMemory = {
    ...memory,
    id: "upload-pending",
    title: "Pending upload rule",
    summary: "keep summary",
    content: "upload body",
    sourceType: "upload",
    status: "pending",
    checksum: "u1",
  };
  const activeUpload: AgentMemory = {
    ...pendingUpload,
    id: "upload-active",
    title: "Active upload rule",
    status: "active",
    checksum: "u2",
  };
  const searchableUpload: AgentMemory = {
    ...pendingUpload,
    id: "upload-searchable",
    title: "Searchable upload rule",
    status: "searchable",
    checksum: "u3",
  };
  const disabledSearchableUpload: AgentMemory = {
    ...pendingUpload,
    id: "upload-disabled-searchable",
    title: "Disabled searchable upload rule",
    status: "disabled",
    restoreStatus: "searchable",
    checksum: "u4",
  };
  vi.spyOn(agentMemoryApi, "list").mockResolvedValue({
    canManage: true,
    items: [pendingUpload, activeUpload, searchableUpload, disabledSearchableUpload],
  });
  const update = vi
    .spyOn(agentMemoryApi, "update")
    .mockResolvedValueOnce({ ...pendingUpload, status: "active", checksum: "u1b" })
    .mockResolvedValueOnce({ ...activeUpload, status: "disabled", checksum: "u2b" })
    .mockResolvedValueOnce({ ...disabledSearchableUpload, status: "searchable", restoreStatus: undefined, checksum: "u4b" });

  setup("personal");

  const pendingTitle = await screen.findByText(pendingUpload.title);
  const pendingCard = pendingTitle.closest("details")!;
  fireEvent.click(pendingTitle);
  fireEvent.click(
    await within(pendingCard).findByRole("button", { name: en.plaza.memory_manager.enable }),
  );
  await waitFor(() =>
    expect(update).toHaveBeenNthCalledWith(
      1,
      "ws",
      "upload-pending",
      "u1",
      expect.objectContaining({ status: "active", title: "Pending upload rule", content: "upload body" }),
    ),
  );

  const activeTitle = screen.getByText(activeUpload.title);
  const activeCard = activeTitle.closest("details")!;
  fireEvent.click(activeTitle);
  fireEvent.click(
    await within(activeCard).findByRole("button", { name: en.plaza.memory_manager.disable }),
  );
  await waitFor(() =>
    expect(update).toHaveBeenNthCalledWith(
      2,
      "ws",
      "upload-active",
      "u2",
      expect.objectContaining({ status: "disabled" }),
    ),
  );

  const searchableTitle = screen.getByText(searchableUpload.title);
  const searchableCard = searchableTitle.closest("details")!;
  fireEvent.click(searchableTitle);
  expect(
    within(searchableCard).queryByRole("button", { name: en.plaza.memory_manager.enable }),
  ).not.toBeInTheDocument();
  expect(
    await within(searchableCard).findByRole("button", { name: en.plaza.memory_manager.disable }),
  ).toBeVisible();

  const disabledSearchableTitle = screen.getByText(disabledSearchableUpload.title);
  const disabledSearchableCard = disabledSearchableTitle.closest("details")!;
  fireEvent.click(disabledSearchableTitle);
  fireEvent.click(
    await within(disabledSearchableCard).findByRole("button", { name: en.plaza.memory_manager.enable }),
  );
  await waitFor(() =>
    expect(update).toHaveBeenNthCalledWith(
      3,
      "ws",
      "upload-disabled-searchable",
      "u4",
      expect.objectContaining({ status: "searchable" }),
    ),
  );

  fireEvent.click(
    within(searchableCard).getByRole("button", { name: en.plaza.memory_manager.edit }),
  );
  expect(
    await screen.findByLabelText(en.plaza.memory_manager.field_title),
  ).toHaveValue(searchableUpload.title);
  expect(
    screen.queryByLabelText(en.plaza.memory_manager.field_status),
  ).not.toBeInTheDocument();
});
