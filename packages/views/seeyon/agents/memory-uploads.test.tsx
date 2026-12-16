import { afterEach, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiError } from "@multica/core/api/client";
import { agentMemoryApi, agentMemoryKeys, agentMemorySchema, type MemoryUploadJob } from "@multica/core/seeyon/agents";
import { MemoryUploads } from "./memory-uploads";
import en from "../../locales/en/agents.json";

vi.mock("../../i18n", () => ({ useT: () => ({ t: (fn: (v: typeof en) => string) => fn(en) }) }));
const clients: QueryClient[] = [];
const entry = agentMemorySchema.parse({ id: "note", kind: "experience", status: "active", title: "Use the verified threshold", content: "content", checksum: "c", agent_id: "agent", scope: "agent", can_edit: true });
const base: MemoryUploadJob = { id: "job", ownerId: "owner", workspaceId: "ws", requestId: "archive", agentId: "agent", filename: "reviews.zip", path: "one.md", status: "queued", waitingReason: "", errorCode: "", resultIds: [], createdAt: "", updatedAt: "2026-11-28T11:30:12.123456Z" };
function setup() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  clients.push(client);
  const onEdit = vi.fn();
  render(<QueryClientProvider client={client}><MemoryUploads agentId="agent" userId="owner" wsId="ws" memories={[entry]} onEdit={onEdit} /></QueryClientProvider>);
  return onEdit;
}
afterEach(() => { cleanup(); clients.splice(0).forEach((c) => c.clear()); vi.restoreAllMocks(); });

it("groups archive documents and reopens an editable result; retries only its failed sibling", async () => {
  vi.spyOn(agentMemoryApi, "uploads").mockResolvedValue({ items: [
    { ...base, status: "failed", errorCode: "model_failed" },
    { ...base, id: "job-2", status: "completed", path: "two.md", resultIds: ["note"] },
    { ...base, id: "another-owner", ownerId: "other", filename: "other-user.zip" },
    { ...base, id: "another-workspace", workspaceId: "other", filename: "other-ws.zip" },
    { ...base, id: "other-job", agentId: "other-agent", filename: "hidden.zip" },
  ] });
  const retry = vi.spyOn(agentMemoryApi, "retryUpload").mockResolvedValue(base);
  const edit = setup();
  fireEvent.click(await screen.findByText("reviews.zip"));
  expect(screen.queryByText("other-user.zip")).not.toBeInTheDocument();
  expect(screen.queryByText("other-ws.zip")).not.toBeInTheDocument();
  expect(screen.queryByText("hidden.zip")).not.toBeInTheDocument();
  fireEvent.click(await screen.findByRole("button", { name: (name) => name.startsWith(entry.title) && name.endsWith(en.plaza.memory_manager.edit) }));
  expect(edit).toHaveBeenCalledWith(entry);
  fireEvent.click(screen.getByRole("button", { name: en.plaza.uploads.retry }));
  await waitFor(() => expect(retry).toHaveBeenCalledWith("ws", "agent", "job", base.updatedAt));
});

it("queues without a bound runtime and checks the existing job without uploading again", async () => {
  vi.spyOn(agentMemoryApi, "uploads").mockResolvedValue({ items: [{ ...base, waitingReason: "runtime_required" }] });
  const retry = vi.spyOn(agentMemoryApi, "retryUpload").mockResolvedValue(base);
  setup();
  fireEvent.click(await screen.findByText("reviews.zip"));
  expect(screen.getByText(en.plaza.uploads.runtime)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: en.plaza.uploads.check_runtime }));
  await waitFor(() => expect(retry).toHaveBeenCalledWith("ws", "agent", "job", base.updatedAt));
});

it("limits concurrent uploads and reuses the same request id on a lost response", async () => {
  vi.spyOn(agentMemoryApi, "uploads").mockResolvedValue({ items: [] });
  const releases: (() => void)[] = [];
  const upload = vi.spyOn(agentMemoryApi, "upload").mockImplementation(async (_ws, _agent, file, requestId) => {
    await new Promise<void>((resolve) => { releases.push(resolve); });
    if (file.name === "one.txt") throw new Error("network");
    return { items: [{ ...base, id: file.name, requestId, path: file.name, filename: file.name }] };
  });
  setup();
  fireEvent.change(screen.getByLabelText(en.plaza.uploads.choose, { selector: "input" }), { target: { files: ["one.txt","two.MD","three.zip","four.md"].map((name) => new File(["review"], name)) } });
  expect(upload).toHaveBeenCalledTimes(3);
  await act(async () => { releases.splice(0).forEach((release) => release()); });
  expect(upload).toHaveBeenCalledTimes(4);
  await act(async () => { releases.splice(0).forEach((release) => release()); });
  fireEvent.click(await screen.findByRole("button", { name: en.plaza.retry }));
  expect(upload.mock.calls[4]![3]).toBe(upload.mock.calls[0]![3]);
  await act(async () => { releases.splice(0).forEach((release) => release()); });
});

it("reconciles a lost upload response from its exact server request and keeps the editable result", async () => {
  const list = vi.spyOn(agentMemoryApi, "uploads").mockResolvedValue({ items: [] });
  vi.spyOn(agentMemoryApi, "upload").mockImplementation(async (_ws, _agent, file) => {
    list.mockResolvedValue({ items: [{ ...base, filename: file.name, path: file.name, requestId: "earlier-canonical-selection", status: "completed", resultIds: [entry.id] }] });
    throw new Error("response lost");
  });
  const edit = setup();
  fireEvent.change(screen.getByLabelText(en.plaza.uploads.choose, { selector: "input" }), { target: { files: [new File(["text"], "recovered.md")] } });
  await screen.findByText(en.plaza.uploads.completed);
  expect(screen.queryByText(en.plaza.uploads.upload_error)).not.toBeInTheDocument();
  fireEvent.click(screen.getByText("recovered.md", { selector: "summary span" }));
  fireEvent.click(await screen.findByRole("button", { name: (name) => name.startsWith(entry.title) && name.endsWith(en.plaza.memory_manager.edit) }));
  expect(edit).toHaveBeenCalledWith(entry);
});

it("can free a queued document without removing the completed sibling's experience", async () => {
  const finished = { ...base, id: "done", path: "kept.md", status: "completed", resultIds: [entry.id] };
  const list = vi.spyOn(agentMemoryApi, "uploads").mockResolvedValue({ items: [base, finished] });
  const discard = vi.spyOn(agentMemoryApi, "discardUpload").mockImplementation(async () => {
    list.mockResolvedValue({ items: [finished] });
    return { deleted: true };
  });
  setup();
  fireEvent.click(await screen.findByText("reviews.zip"));
  fireEvent.click(await screen.findByRole("button", { name: en.plaza.uploads.discard }));
  await waitFor(() => expect(discard).toHaveBeenCalledWith("ws", "agent", base.id));
  await waitFor(() => expect(screen.queryByRole("button", { name: en.plaza.uploads.discard })).not.toBeInTheDocument());
  expect(screen.getByRole("button", { name: (name) => name.startsWith(entry.title) && name.endsWith(en.plaza.memory_manager.edit) })).toBeVisible();
});

it("drains new drops during a batch and merges receipts by the canonical batch ID", async () => {
  const rows = [{ ...base, status: "completed", resultIds: [entry.id] }];
  vi.spyOn(agentMemoryApi, "uploads").mockResolvedValue({ items: rows });
  const waiting: (() => void)[] = [];
  const upload = vi.spyOn(agentMemoryApi, "upload").mockImplementation(async () => {
    await new Promise<void>((resolve) => waiting.push(resolve));
    return { items: rows };
  });
  setup();
  const section = screen.getByRole("region", { name: en.plaza.uploads.heading });
  const files = Array.from({ length: 5 }, () => new File(["identical"], "reviews.zip"));
  fireEvent.drop(section, { dataTransfer: { files: files.slice(0, 3) } });
  fireEvent.drop(section, { dataTransfer: { files: files.slice(3) } });
  expect(upload).toHaveBeenCalledTimes(3);
  await act(async () => waiting.splice(0).forEach((resolve) => resolve()));
  expect(upload).toHaveBeenCalledTimes(5);
  await act(async () => waiting.splice(0).forEach((resolve) => resolve()));
  expect(screen.getAllByText("reviews.zip", { selector: "summary span" })).toHaveLength(1);
  expect(screen.getByText(en.plaza.uploads.reused)).toBeVisible();
  expect(screen.queryByText(en.plaza.uploads.upload_error)).not.toBeInTheDocument();
});

it("shows the server reconciliation counts including protected entries", async () => {
  vi.spyOn(agentMemoryApi, "uploads").mockResolvedValue({ items: [{
    ...base, status: "completed", deltaCounts: { inserted: 0, updated: 1, unchanged: 13, protected: 2 },
  }] });
  setup();
  expect((await screen.findByText(en.plaza.uploads.delta.updated)).nextElementSibling).toHaveTextContent("1");
  expect(screen.getByText(en.plaza.uploads.delta.protected).nextElementSibling).toHaveTextContent("2");
});

it("shows file coverage separately from the number of saved experiences", async () => {
  vi.spyOn(agentMemoryApi, "uploads").mockResolvedValue({ items: [{
    ...base, status: "completed", coverage: {total: 23, reviewed: 22, skipped: 1, withResults: 8},
  }] });
  setup();
  expect((await screen.findByText(en.plaza.uploads.reviewed_files)).nextElementSibling).toHaveTextContent("22/23");
  expect(screen.getByText(en.plaza.uploads.files_with_results).nextElementSibling).toHaveTextContent("8");
  expect(screen.queryByText(en.plaza.uploads.legacy_coverage)).not.toBeInTheDocument();
});

it("explains how many saved entries are awaiting activation", async () => {
  vi.spyOn(agentMemoryApi, "uploads").mockResolvedValue({ items: [{
    ...base, status: "completed", deltaCounts: { inserted: 12, updated: 0, unchanged: 2, protected: 0, pendingActivation: 5 },
  }] });
  setup();
  expect((await screen.findByText(en.plaza.uploads.pending_new)).nextElementSibling).toHaveTextContent("5");
  expect(screen.getByText(en.plaza.uploads.delta.inserted).nextElementSibling).toHaveTextContent("12");
});

it("includes historical searchable findings in the inserted total", async () => {
  vi.spyOn(agentMemoryApi, "uploads").mockResolvedValue({ items: [{
    ...base, status: "completed", deltaCounts: { inserted: 12, updated: 0, unchanged: 2, protected: 0, searchable: 5 },
  }] });
  setup();
  expect((await screen.findByText(en.plaza.uploads.delta.inserted)).nextElementSibling).toHaveTextContent("12");
  expect(screen.queryByText(en.plaza.uploads.searchable_entry)).not.toBeInTheDocument();
  expect(screen.queryByText(en.plaza.uploads.pending_new)).not.toBeInTheDocument();
});

it("invalidates agent memories and renders partial coverage when a partial review saves cards", async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  clients.push(client);
  const invalidate = vi.spyOn(client, "invalidateQueries");
  vi.spyOn(agentMemoryApi, "uploads").mockResolvedValue({ items: [{
    ...base,
    status: "failed",
    errorCode: "partial_review",
    resultIds: [entry.id],
    coverage: { total: 10, reviewed: 4, skipped: 1, withResults: 2 },
  }] });
  render(
    <QueryClientProvider client={client}>
      <MemoryUploads agentId="agent" userId="owner" wsId="ws" memories={[entry]} onEdit={vi.fn()} />
    </QueryClientProvider>,
  );
  fireEvent.click(await screen.findByText("reviews.zip"));
  expect((await screen.findByText(en.plaza.uploads.reviewed_files)).nextElementSibling).toHaveTextContent("4/10");
  expect(screen.getByText(en.plaza.uploads.partial_review)).toBeVisible();
  expect(screen.getByRole("button", { name: (name) => name.startsWith(entry.title) && name.endsWith(en.plaza.memory_manager.edit) })).toBeVisible();
  await waitFor(() =>
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: agentMemoryKeys.scope("owner", "ws", { agentId: "agent" }),
      exact: true,
    }),
  );
});

it("explains specific ZIP expansion limits instead of the 1 MiB archive message", async () => {
  vi.spyOn(agentMemoryApi, "uploads").mockResolvedValue({ items: [] });
  vi.spyOn(agentMemoryApi, "upload")
    .mockRejectedValueOnce(new ApiError("too many", 413, "Payload Too Large", { code: "memory_upload_too_many_files" }))
    .mockRejectedValueOnce(new ApiError("entry too big", 413, "Payload Too Large", { code: "memory_upload_entry_too_large" }))
    .mockRejectedValueOnce(new ApiError("archive too big", 413, "Payload Too Large", { code: "memory_upload_uncompressed_too_large" }));
  setup();
  const input = screen.getByLabelText(en.plaza.uploads.choose);
  const files = [
    new File(["pk"], "many.zip", { type: "application/zip" }),
    new File(["pk"], "entry.zip", { type: "application/zip" }),
    new File(["pk"], "total.zip", { type: "application/zip" }),
  ];
  fireEvent.change(input, { target: { files } });
  expect(await screen.findByText(en.plaza.uploads.too_many_files)).toBeVisible();
  expect(await screen.findByText(en.plaza.uploads.entry_too_large)).toBeVisible();
  expect(await screen.findByText(en.plaza.uploads.uncompressed_too_large)).toBeVisible();
  expect(screen.queryByText(en.plaza.uploads.too_large)).not.toBeInTheDocument();
});
