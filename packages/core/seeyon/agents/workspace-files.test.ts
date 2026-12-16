// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  workspaceFileApi,
  workspaceFileKeys,
  workspaceFileResultSchema,
} from "./workspace-files";
const request = vi.hoisted(() => vi.fn());
vi.mock("../../api", () => ({ api: { requestJSON: request } }));
const result = {
  path: "AGENTS.md",
  content: "# Rules",
  checksum: "a".repeat(64),
  read_at: "2026-11-14T00:00:00Z",
  writable: true,
  scope: "workspace",
};
const operation = {
  id: "operation",
  agent_id: "agent",
  runtime_id: "runtime",
  path: "AGENTS.md",
  action: "read",
  status: "completed",
  result,
};
beforeEach(() => request.mockReset());
describe("workspace files API", () => {
  it("scopes every request to the explicit workspace and encodes agent identity", async () => {
    request.mockResolvedValue({
      agent_id: "a/b",
      runtime_id: "rt",
      supported: true,
      paths: [],
    });
    await workspaceFileApi.options("ws", "a/b");
    expect(request).toHaveBeenCalledWith(
      "/api/seeyon/agents/workspace-files/options?agent_id=a%2Fb",
      expect.objectContaining({
        headers: { "X-Workspace-ID": "ws", "X-Workspace-Slug": "" },
      }),
    );
    expect(workspaceFileKeys.options("alice", "ws", "agent")).not.toEqual(
      workspaceFileKeys.options("bob", "ws", "agent"),
    );
    expect(
      workspaceFileKeys.operation("alice", "ws", "agent", "op"),
    ).not.toEqual(workspaceFileKeys.operation("alice", "other", "agent", "op"));
  });
  it("does not send a client supplied root and retains the idempotency key on retry", async () => {
    request.mockResolvedValue({ ...operation, action: "write" });
    const input = {
      agentId: "agent",
      requestId: "stable-id",
      path: "AGENTS.md",
      action: "write" as const,
      expectedChecksum: result.checksum,
      content: "changed",
    };
    await workspaceFileApi.start("ws", input);
    await workspaceFileApi.start("ws", input);
    const body = JSON.parse(request.mock.calls[0]![1].body);
    expect(body).toEqual({
      agent_id: "agent",
      request_id: "stable-id",
      path: "AGENTS.md",
      action: "write",
      expected_checksum: result.checksum,
      content: "changed",
    });
    expect(request.mock.calls[0]![1].body).toEqual(
      request.mock.calls[1]![1].body,
    );
  });
  it("rejects a missing content checksum rather than enabling edits", async () => {
    request.mockResolvedValue({
      ...operation,
      result: { ...result, checksum: "invalid" },
    });
    await expect(workspaceFileApi.operation("ws", "op")).rejects.toThrow(
      "invalid_workspace_file_response",
    );
  });
  it("never enables editing from absent or unknown write scope", () => {
    expect(
      workspaceFileResultSchema.parse({ ...result, scope: "unknown" }).writable,
    ).toBe(false);
    expect(
      workspaceFileResultSchema.parse({ ...result, scope: undefined }).writable,
    ).toBe(false);
    expect(
      workspaceFileResultSchema.parse({ ...result, writable: undefined })
        .writable,
    ).toBe(false);
  });
  it("preserves an unknown operation status instead of reporting completion", async () => {
    request.mockResolvedValue({
      ...operation,
      status: "future-state",
      result: null,
    });
    expect(await workspaceFileApi.operation("ws", "op")).toMatchObject({
      status: "future-state",
      result: null,
    });
  });
});

it("links a directory on the expected machine without changing an unseen binding", async () => {
  request.mockResolvedValue({
    agent_id: "agent",
    runtime_id: "rt",
    binding_source: "manual",
    can_bind: true,
    snapshot: result,
    local_root: "/project",
  });
  const response = await workspaceFileApi.bind("ws", "agent", "rt", "", "/project", "a".repeat(64));
  expect(JSON.parse(request.mock.calls[0]![1].body)).toEqual({
    agent_id: "agent", runtime_id: "rt", expected_root: "", expected_binding_key: "a".repeat(64), local_root: "/project",
  });
  expect(response).toMatchObject({
    bindingSource: "manual", canBind: true, importSupported: false,
    snapshot: { content: "# Rules", checksum: result.checksum },
  });
  request.mockResolvedValue({agent_id: "agent", snapshot: {content: "# unverifiable"}});
  await expect(workspaceFileApi.options("ws", "agent")).rejects.toThrow();
});

it("rejects malformed memory import counts", async () => {
  request.mockResolvedValue({
    ...operation, action: "import_memory", path: ".memory/entries", result: null,
    import_summary: {added: -1, updated: 1, unchanged: 0, preserved: 0, skipped: 0},
  });
  await expect(workspaceFileApi.operation("ws", "operation")).rejects.toThrow();
});
