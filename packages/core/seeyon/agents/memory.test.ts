// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";
const request = vi.hoisted(() => vi.fn());
vi.mock("../../api", () => ({ api: { requestJSON: request } }));
import {
  agentMemoryApi,
  agentMemoryKeys,
  agentMemorySchema,
  canViewAgentMemory,
  type MemoryInput,
} from "./memory";

const wire = {
  id: "memory",
  kind: "experience",
  title: "Build recovery",
  content: "Run the focused check.",
  checksum: "digest",
  status: "active",
  load_mode: "matched",
  can_edit: true,
};
const input: MemoryInput = {
  kind: "experience",
  title: "Build recovery",
  content: wire.content,
  summary: "",
  category: "Build",
  tags: ["node"],
  projectId: "project",
  taskType: "build",
  loadMode: "matched",
  status: "active",
};
beforeEach(() => {
  request.mockReset();
});
describe("managed Agent memory contract", () => {
  it("validates scoped metadata-only change records", async () => {
    request.mockResolvedValue({
      items: [
        {
          id: "event",
          memory_id: "memory",
          title: "Build guidance",
          action: "updated",
          actor_id: "publisher",
          created_at: "2026-11-10T00:00:00Z",
          previous_checksum: "before",
          checksum: "after",
          content: "not part of the audit contract",
        },
      ],
    });
    const result = await agentMemoryApi.events("ws", { listingId: "listing" });
    expect(request.mock.calls[0]![0]).toBe(
      "/api/seeyon/agents/memory/events?listing_id=listing",
    );
    expect(result.items[0]).toMatchObject({
      actorId: "publisher",
      previousChecksum: "before",
      checksum: "after",
    });
    expect(result.items[0]).not.toHaveProperty("content");
    request.mockResolvedValue({ items: [{ title: "incomplete" }] });
    await expect(
      agentMemoryApi.events("ws", { listingId: "listing" }),
    ).rejects.toThrow("invalid_memory_response");
  });
  it("requires owner, workspace and user-Agent eligibility for the memory surface", () => {
    const agent = {
      owner_id: "owner",
      workspace_id: "ws",
      seeyon_memory_eligible: true,
    };
    expect(canViewAgentMemory(agent, "owner", "ws")).toBe(true);
    expect(canViewAgentMemory(agent, "other", "ws")).toBe(true);
    expect(canViewAgentMemory(agent, "owner", "other")).toBe(false);
    expect(
      canViewAgentMemory(
        { ...agent, seeyon_memory_eligible: undefined },
        "owner",
        "ws",
      ),
    ).toBe(false);
    expect(
      canViewAgentMemory({ ...agent, system_key: "mika" }, "owner", "ws"),
    ).toBe(false);
  });
  it("preserves an explicit unsupported runtime without assuming support from a missing flag", async () => {
    request.mockResolvedValue({
      items: [],
      can_manage: true,
      runtime_supported: false,
    });
    expect(await agentMemoryApi.list("ws", { agentId: "agent" })).toMatchObject(
      { canManage: true, runtimeSupported: false },
    );
    request.mockResolvedValue({
      items: [],
      can_manage: true,
      runtime_supported: "yes",
    });
    expect(
      (await agentMemoryApi.list("ws", { agentId: "agent" })).runtimeSupported,
    ).toBeUndefined();
  });
  it("scopes queries by account, workspace, resource kind and identity", async () => {
    request.mockResolvedValue({ items: [wire], can_manage: true });
    const result = await agentMemoryApi.list("workspace", { agentId: "a/b" });
    expect(request).toHaveBeenCalledWith(
      "/api/seeyon/agents/memory?agent_id=a%2Fb",
      expect.objectContaining({
        headers: { "X-Workspace-ID": "workspace", "X-Workspace-Slug": "" },
      }),
    );
    expect(result.items[0]).toMatchObject({
      canEdit: true,
      loadMode: "matched",
      tags: [],
    });
    expect(
      agentMemoryKeys.scope("alice", "one", { agentId: "id" }),
    ).not.toEqual(agentMemoryKeys.scope("bob", "one", { agentId: "id" }));
    expect(
      agentMemoryKeys.scope("alice", "one", { agentId: "id" }),
    ).not.toEqual(agentMemoryKeys.scope("alice", "two", { agentId: "id" }));
    expect(
      agentMemoryKeys.scope("alice", "one", { agentId: "id" }),
    ).not.toEqual(agentMemoryKeys.scope("alice", "one", { listingId: "id" }));
  });
  it("keeps unknown future enum values readable but prevents accidental rewrites", () => {
    expect(agentMemorySchema.parse({ ...wire, kind: "future" })).toMatchObject({
      kind: "future",
      canEdit: false,
    });
    expect(
      agentMemorySchema.parse({ ...wire, load_mode: "future" }).canEdit,
    ).toBe(false);
    expect(agentMemorySchema.parse({ ...wire, status: "future" }).canEdit).toBe(
      false,
    );
    expect(
      agentMemorySchema.parse({ ...wire, can_edit: undefined }).canEdit,
    ).toBe(false);
  });
  it("rejects malformed mutation responses instead of reporting a saved memory", async () => {
    request.mockResolvedValue({ success: true });
    await expect(
      agentMemoryApi.create("ws", { listingId: "listing" }, input),
    ).rejects.toThrow("invalid_memory_response");
    await expect(
      agentMemoryApi.remove("ws", "memory", "digest"),
    ).rejects.toThrow("invalid_memory_response");
  });
  it("sends an import request ID only when provided", async () => {
    request.mockResolvedValue(wire);
    const scope = { listingId: "listing" };
    const requestId = "3c6d7639-3af0-4ab7-b3b1-20fa5bc9fc14";
    await agentMemoryApi.create("ws", scope, input);
    await agentMemoryApi.create("ws", scope, input, requestId);
    const ordinary = JSON.parse(request.mock.calls[0]![1].body);
    expect(ordinary).not.toHaveProperty("request_id");
    expect(JSON.parse(request.mock.calls[1]![1].body)).toEqual({ ...ordinary, request_id: requestId });
  });
  it("sends optimistic checksums and excludes immutable source/ownership metadata", async () => {
    request.mockResolvedValue(wire);
    await agentMemoryApi.update("ws", "memory", "old-digest", input);
    const [path, options] = request.mock.calls[0]!;
    expect(path).toBe("/api/seeyon/agents/memory/memory");
    expect(options.method).toBe("PATCH");
    expect(JSON.parse(options.body)).toEqual({
      kind: "experience",
      title: "Build recovery",
      content: wire.content,
      summary: "",
      category: "Build",
      tags: ["node"],
      project_id: "project",
      task_type: "build",
      load_mode: "matched",
      status: "active",
      checksum: "old-digest",
    });
    request.mockResolvedValue({ deleted: true });
    await agentMemoryApi.remove("ws", "memory", "current-digest");
    expect(JSON.parse(request.mock.calls[1]![1].body)).toEqual({
      checksum: "current-digest",
    });
  });
  it("propagates conflict responses so the UI can retain the draft", async () => {
    request.mockRejectedValue(new Error("memory_conflict"));
    await expect(
      agentMemoryApi.update("ws", "memory", "old", input),
    ).rejects.toThrow("memory_conflict");
  });
  it("accepts pending delivery with no snapshot or entries", async () => {
    request.mockResolvedValue({
      status: "pending",
      checksum: "",
      captured_at: "",
      delivered_at: "",
      entries: [],
    });
    expect(await agentMemoryApi.run("ws", "run")).toEqual({
      status: "pending",
      checksum: "",
      capturedAt: "",
      deliveredAt: "",
      entries: [],
    });
  });
  it("validates run delivery metadata and keeps unknown states explicit", async () => {
    request.mockResolvedValue({
      status: "future",
      checksum: "digest",
      entries: [
        {
          id: "one",
          title: "Guidance",
          kind: "rule",
          scope: "listing",
          checksum: "onehash",
        },
      ],
    });
    expect(await agentMemoryApi.run("ws", "run")).toMatchObject({
      status: "future",
      deliveredAt: "",
      entries: [{ selected: false }],
    });
    request.mockResolvedValue({
      status: "delivered",
      checksum: "digest",
      entries: "invalid",
    });
    await expect(agentMemoryApi.run("ws", "run")).rejects.toThrow(
      "invalid_memory_response",
    );
  });
});
