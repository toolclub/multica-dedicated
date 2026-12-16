// @vitest-environment node
import { beforeEach, expect, it, vi } from "vitest";
import {
  memorySyncApi,
  memorySyncOptions,
  memorySyncSchema,
} from "./memory-sync";
const request = vi.hoisted(() => vi.fn());
vi.mock("../../api", () => ({ api: { requestJSON: request } }));
beforeEach(() => request.mockReset());
const receipt = {
  agent_id: "agent",
  runtime_id: "runtime",
  supported: true,
  status: "synced",
  desired_checksum: "new",
  confirmed_checksum: "new",
  confirmed_at: "2026-11-14T00:00:00Z",
  entries: [],
};
it("never presents an unknown or mismatched receipt as current", () => {
  expect(memorySyncSchema.parse(receipt).status).toBe("synced");
  for (const patch of [
    { status: "future-state" },
    { confirmed_checksum: "old" },
    { desired_checksum: "" },
    { confirmed_at: "" },
    { confirmed_at: "not-a-date" },
  ])
    expect(memorySyncSchema.parse({ ...receipt, ...patch }).status).toBe(
      "unconfirmed",
    );
  expect(
    memorySyncSchema.parse({ agent_id: "agent", status: "pending" }).supported,
  ).toBe(false);
});
it("pins requests and caches to explicit owner and workspace and sends no client directory", async () => {
  request.mockResolvedValue(receipt);
  await memorySyncApi.status("workspace", "a/b");
  expect(request).toHaveBeenCalledWith(
    "/api/seeyon/agents/memory/sync?agent_id=a%2Fb",
    expect.objectContaining({
      headers: { "X-Workspace-ID": "workspace", "X-Workspace-Slug": "" },
    }),
  );
  request.mockResolvedValue({
    id: "request",
    agent_id: "agent",
    status: "pending",
  });
  await memorySyncApi.start("workspace", "agent", "request");
  expect(JSON.parse(request.mock.calls[1]![1].body)).toEqual({
    agent_id: "agent",
    request_id: "request",
  });
  expect(memorySyncOptions("alice", "workspace", "agent").queryKey).not.toEqual(
    memorySyncOptions("bob", "workspace", "agent").queryKey,
  );
  expect(memorySyncOptions("alice", "workspace", "agent").queryKey).not.toEqual(
    memorySyncOptions("alice", "other", "agent").queryKey,
  );
});
it("rejects malformed receipt entries instead of rendering unverifiable content", async () => {
  request.mockResolvedValue({
    ...receipt,
    entries: [{ id: "x", title: "x", content: "body" }],
  });
  await expect(memorySyncApi.status("workspace", "agent")).rejects.toThrow(
    "invalid_memory_sync_response",
  );
});
