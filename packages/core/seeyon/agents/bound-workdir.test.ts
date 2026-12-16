// @vitest-environment node

import { describe, expect, it, vi } from "vitest";
import { api } from "../../api";
import { boundWorkdirSchema, setBoundWorkdir } from "./bound-workdir";

vi.mock("../../api", () => ({ api: { requestJSON: vi.fn() } }));

describe("bound workdir API", () => {
  it("defaults absent optional fields without enabling writes", () => {
    expect(boundWorkdirSchema.parse({ path: "", revision: "", runtime_id: "r", configured: false })).toMatchObject({
      path: "", runtimeId: "r", configured: false, canBind: false, stale: false,
    });
  });

  it.each(["/workspace/new", ""])("includes the displayed revision when saving %j", async (path) => {
    vi.mocked(api.requestJSON).mockResolvedValue({ path, revision: "next", runtime_id: "r", configured: Boolean(path) });
    await setBoundWorkdir("ws", "agent", "r", path, "seen");
    expect(api.requestJSON).toHaveBeenCalledWith("/api/seeyon/agents/bound-workdir", expect.objectContaining({
      body: JSON.stringify({ agent_id: "agent", runtime_id: "r", path, expected_revision: "seen" }),
    }));
  });

  it("rejects a malformed save confirmation instead of treating it as an unbind", async () => {
    vi.mocked(api.requestJSON).mockResolvedValue({ path: null, configured: "false" });
    await expect(setBoundWorkdir("ws", "agent", "runtime", "", "seen")).rejects.toThrow("invalid_bound_workdir_response");
  });
});
