// @vitest-environment node

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "../../api";
import { agentAppsApi } from "./api";

vi.mock("../../api", () => ({ api: { requestJSON: vi.fn() } }));

beforeEach(() => vi.mocked(api.requestJSON).mockReset());
afterEach(() => vi.restoreAllMocks());
describe("agent application API", () => {
  it("scopes encoded agent and app paths to the current workspace", async () => {
    const request = vi.spyOn(api, "requestJSON").mockResolvedValue({ definition: { id: "figma", name: "Figma" }, status: "runtime_changed" });
    const app = await agentAppsApi.detail("workspace", "agent/id", "app/name");
    expect(app.status).toBe("runtime_changed");
    expect(request).toHaveBeenCalledWith("/api/seeyon/agentapps/agents/agent%2Fid/apps/app%2Fname", expect.objectContaining({ headers: { "X-Workspace-ID": "workspace" } }));
  });

  it("sends reauthorization for an explicit account and preserves callback URL only in the POST body", async () => {
    const operation = { id: "op", agent_id: "a", app_id: "figma", status: "awaiting_authorization" };
    const request = vi.spyOn(api, "requestJSON").mockResolvedValue(operation);
    await agentAppsApi.connect("ws", "a", "figma", { accountId: "account" });
    expect(request).toHaveBeenLastCalledWith(expect.any(String), expect.objectContaining({ body: JSON.stringify({ account_id: "account" }) }));
    const callback = "http://127.0.0.1:1234/callback?code=sensitive&state=state";
    await agentAppsApi.callback("ws", "op", callback);
    expect(request).toHaveBeenLastCalledWith("/api/seeyon/agentapps/operations/op/callback", expect.objectContaining({ method: "POST", body: JSON.stringify({ callback_url: callback }) }));
  });

  it("rejects malformed operation and detail responses", async () => {
    vi.spyOn(api, "requestJSON").mockResolvedValue({ id: "wrong" });
    await expect(agentAppsApi.connect("ws", "a", "figma")).rejects.toThrow("Invalid application response");
    await expect(agentAppsApi.detail("ws", "a", "figma")).rejects.toThrow("Invalid application response");
  });

  it("checks a connection only through the explicit refresh action", async () => {
    const request = vi.spyOn(api, "requestJSON").mockResolvedValue({ definition: { id: "figma", name: "Figma" }, status: "needs_authorization" });
    const app = await agentAppsApi.refresh("workspace", "agent", "figma");
    expect(app.status).toBe("needs_authorization");
    expect(request).toHaveBeenCalledWith("/api/seeyon/agentapps/agents/agent/apps/figma/refresh", expect.objectContaining({ method: "POST" }));
  });

  it("accepts an idempotently resumed authorization operation", async () => {
    const wire = { id: "existing-operation", agent_id: "agent", app_id: "figma", status: "awaiting_authorization", authorization_url: "https://www.figma.com/oauth/mcp?state=existing", automatic_callback: true };
    const request = vi.spyOn(api, "requestJSON").mockResolvedValue(wire);
    const first = await agentAppsApi.connect("workspace", "agent", "figma");
    const resumed = await agentAppsApi.connect("workspace", "agent", "figma");
    expect(resumed.id).toBe(first.id);
    expect(resumed.authorizationUrl).toBe(first.authorizationUrl);
    expect(resumed.automaticCallback).toBe(true);
    expect(request).toHaveBeenCalledTimes(2);
  });
});
