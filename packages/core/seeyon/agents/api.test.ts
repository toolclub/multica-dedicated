// @vitest-environment node
import { describe, it, expect, vi, beforeEach } from "vitest";
const request = vi.hoisted(() => vi.fn());
vi.mock("../../api", () => ({ api: { requestJSON: request } }));
import { plazaApi } from "./api";
import { plazaKeys } from "./queries";
const op = {
  id: "operation",
  owner_id: "u",
  workspace_id: "w",
  kind: "install",
  state: "pending",
  selection: { name: "N", local_root: "/workspace", runtime_id: "r" },
};
beforeEach(() => request.mockReset());
describe("plaza authenticated transport", () => {
  it("preserves omitted and empty experience selections and returns frozen references", async () => {
    const ref = { id: "row-id", checksum: "reviewed-revision" };
    const selection = { workspaceId: "w", runtimeId: "r", sourceAgentId: "a", localRoot: "/workspace", name: "Title", requestKey: "key", productLine: "" as const };
    for (const refs of [undefined, [], [ref]]) {
      request.mockResolvedValue({ ...op, selection: { ...op.selection, memory_entries: refs } });
      const draft = await plazaApi.prepare({ ...selection, memoryEntries: refs, memoryMode: "entries" });
      const sent = JSON.parse(request.mock.lastCall![1].body);
      expect(sent.memory_mode).toBe("entries");
      expect(Object.hasOwn(sent, "memory_entries")).toBe(refs !== undefined);
      expect(sent.memory_entries).toEqual(refs);
      expect(draft.selection.memoryEntries).toEqual(refs);
    }
  });

  it("sends secrets only in install body, separate from portable selection, with full access", async () => {
    request.mockResolvedValue(op);
    await plazaApi.install(
      "listing",
      {
        workspaceId: "w",
        runtimeId: "r",
        helperAgentId: "stale-helper",
        localRoot: "/workspace",
        name: "N",
        productLine: "comi",
        installMode: "new",
        requestKey: "uuid",
      },
      { server: "https://git.example", user: "me", token: "private-token" },
    );
    const [path, init] = request.mock.calls[0]!;
    expect(path).toBe("/api/seeyon/agents/listing/install");
    const body = JSON.parse(init.body);
    expect(body.gitlab.token).toBe("private-token");
    expect(body.full_access).toBe(true);
    expect(body.helper_agent_id).toBe("");
    expect(body.product_line).toBe("comi");
    expect(body.install_mode).toBe("new");
    expect(path).not.toContain("private-token");
    expect(JSON.stringify(plazaKeys.operation("u", "operation"))).not.toContain(
      "private-token",
    );
  });
  it("fails mutation on malformed response instead of reporting success", async () => {
    request.mockResolvedValue({ success: true });
    await expect(plazaApi.register("op", "Agent")).rejects.toThrow(
      "invalid_plaza_response",
    );
  });
  it("loads workspace tags and rejects malformed tag responses", async () => {
    request.mockResolvedValueOnce({ roles: null });
    await expect(plazaApi.listRoles("w")).resolves.toEqual([]);
    expect(request).toHaveBeenLastCalledWith(
      "/api/seeyon/agents/roles",
      expect.objectContaining({ headers: expect.objectContaining({ "X-Workspace-ID": "w" }) }),
    );
    request.mockResolvedValueOnce({ roles: [42] });
    await expect(plazaApi.listRoles("w")).rejects.toThrow("invalid_plaza_response");
    request.mockResolvedValueOnce({});
    await expect(plazaApi.updateRole("listing", "tag:Frontend", "w"))
      .rejects.toThrow("invalid_plaza_response");
  });
  it("returns future operation states verbatim", async () => {
    request.mockResolvedValue({ ...op, state: "new_server_state" });
    expect((await plazaApi.operation("operation")).state).toBe(
      "new_server_state",
    );
  });
  it("keeps account-owned query data separate", () => {
    expect(plazaKeys.operations("alice")).not.toEqual(
      plazaKeys.operations("bob"),
    );
    expect(plazaKeys.listings("alice")).not.toEqual(plazaKeys.listings("bob"));
  });
  it("searches the server catalog beyond the first local result page", async () => {
    request.mockResolvedValue({ items: [] });
    await plazaApi.list("产品 + Agent");
    expect(request.mock.calls[0]?.[0]).toBe(
      "/api/seeyon/agents/?q=%E4%BA%A7%E5%93%81+%2B+Agent",
    );
  });
  it("sends an explicit update target while preserving the selected directory", async () => {
    request.mockResolvedValue(op);
    await plazaApi.install("listing", {
      workspaceId: "w",
      runtimeId: "r",
      localRoot: "/existing",
      name: "N",
      productLine: "v8",
      installMode: "existing",
      requestKey: "uuid",
      targetAgentId: "existing-agent",
    });
    const body = JSON.parse(request.mock.calls[0]?.[1].body);
    expect(body.target_agent_id).toBe("existing-agent");
    expect(body.local_root).toBe("/existing");
    expect(body.gitlab).toBeUndefined();
  });
});
