// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient, setApiInstance } from "../../api";
import { sharingApi } from "./api";
import { sharingKeys } from "./queries";

const wire = {
  agent_id: "agent-1",
  name: "ops-platform",
  source_workspace_id: "ws-src",
  source_workspace_name: "zhongduanceshibu",
  created_at: "2026-10-01T08:00:00Z",
  status: "active",
};

beforeEach(() => {
  vi.restoreAllMocks();
  setApiInstance(new ApiClient("http://example.test"));
});

describe("sharing API boundary", () => {
  it("reads the governance roster from the workspace-scoped endpoint", async () => {
    const request = vi
      .spyOn(ApiClient.prototype, "requestJSON")
      .mockResolvedValueOnce([wire]);
    const entries = await sharingApi.fetchGovernance();
    expect(request.mock.calls[0]?.[0]).toBe("/api/agents/foreign");
    expect(entries[0]).toMatchObject({ agentId: "agent-1", status: "active" });
  });

  it("fails closed when the roster body is malformed", async () => {
    vi.spyOn(ApiClient.prototype, "requestJSON").mockResolvedValueOnce([
      { name: "no id at all" },
    ]);
    await expect(sharingApi.fetchGovernance()).rejects.toThrow(
      "Invalid governance response",
    );
  });

  it("sends decisions to the path workspace, not the header", async () => {
    const request = vi
      .spyOn(ApiClient.prototype, "requestJSON")
      .mockResolvedValueOnce({
        agent_id: "agent-1",
        workspace_id: "ws-rx",
        status: "rejected",
        decided_by: "user-9",
        decided_at: "2026-10-16T08:00:00Z",
      });
    const decision = await sharingApi.decideShare("agent-1", "ws-rx", "rejected");
    expect(request.mock.calls[0]?.[0]).toBe("/api/agents/agent-1/shares/ws-rx");
    expect(request.mock.calls[0]?.[1]).toMatchObject({ method: "PATCH" });
    expect(JSON.parse(String(request.mock.calls[0]?.[1]?.body))).toEqual({
      status: "rejected",
    });
    expect(decision).toMatchObject({ status: "rejected", decidedBy: "user-9" });
  });

  it("escapes path segments and resolves removal without a body", async () => {
    const request = vi
      .spyOn(ApiClient.prototype, "requestJSON")
      .mockResolvedValueOnce(undefined);
    await expect(
      sharingApi.removeShare("agent/1", "ws rx"),
    ).resolves.toBeUndefined();
    expect(request.mock.calls[0]?.[0]).toBe(
      "/api/agents/agent%2F1/shares/ws%20rx",
    );
    expect(request.mock.calls[0]?.[1]).toMatchObject({ method: "DELETE" });
  });

  it("reads the policy and defaults an unknown value to allow", async () => {
    const request = vi
      .spyOn(ApiClient.prototype, "requestJSON")
      .mockResolvedValueOnce({ policy: "not_a_policy" });
    await expect(sharingApi.fetchPolicy()).resolves.toBe("allow");
    expect(request.mock.calls[0]?.[0]).toBe("/api/foreign-agent-policy");
  });

  it("omits confirm on the preflight call and sends it on the retry", async () => {
    const request = vi
      .spyOn(ApiClient.prototype, "requestJSON")
      .mockResolvedValue({ policy: "allow", applied: false });
    await sharingApi.updatePolicy("deny");
    expect(JSON.parse(String(request.mock.calls[0]?.[1]?.body))).toEqual({
      policy: "deny",
    });
    await sharingApi.updatePolicy("deny", true);
    expect(JSON.parse(String(request.mock.calls[1]?.[1]?.body))).toEqual({
      policy: "deny",
      confirm: true,
    });
  });

  it("unwraps publisher usage entries and never fabricates them", async () => {
    vi.spyOn(ApiClient.prototype, "requestJSON").mockResolvedValueOnce({
      entries: [
        {
          workspace_id: "ws-rx",
          workspace_name: "comi-app",
          status: "active",
          calls: 3,
          last_used_at: "2026-10-16T07:00:00Z",
          last_failure_reason: null,
        },
      ],
    });
    await expect(sharingApi.fetchShareUsage("agent-1")).resolves.toEqual([
      expect.objectContaining({ workspaceId: "ws-rx", calls: 3 }),
    ]);
  });

  it("reads the credential policy and defaults an unknown mode to off", async () => {
    const request = vi
      .spyOn(ApiClient.prototype, "requestJSON")
      .mockResolvedValueOnce({ mode: "future_mode" });
    await expect(sharingApi.fetchCredentialPolicy()).resolves.toBe("off");
    expect(request.mock.calls[0]?.[0]).toBe("/api/credential-sharing-policy");
  });

  it("writes the credential mode and returns the effective value", async () => {
    const request = vi
      .spyOn(ApiClient.prototype, "requestJSON")
      .mockResolvedValueOnce({ mode: "required" });
    await expect(sharingApi.updateCredentialPolicy("required")).resolves.toBe(
      "required",
    );
    expect(request.mock.calls[0]?.[0]).toBe("/api/credential-sharing-policy");
    expect(request.mock.calls[0]?.[1]).toMatchObject({ method: "PUT" });
    expect(JSON.parse(String(request.mock.calls[0]?.[1]?.body))).toEqual({
      mode: "required",
    });
  });

  it("fails closed when the credential policy body is malformed", async () => {
    vi.spyOn(ApiClient.prototype, "requestJSON").mockResolvedValueOnce(
      "not-an-object",
    );
    await expect(sharingApi.fetchCredentialPolicy()).rejects.toThrow(
      "Invalid credential policy response",
    );
  });

  it("does not report a malformed usage body as an empty summary", async () => {
    vi.spyOn(ApiClient.prototype, "requestJSON").mockResolvedValueOnce({
      entries: "nope",
    });
    await expect(sharingApi.fetchShareUsage("agent-1")).rejects.toThrow(
      "Invalid share usage response",
    );
  });
});

describe("sharing query keys", () => {
  it("scopes every key to the workspace", () => {
    expect(sharingKeys.all("ws-1")).toEqual([
      "workspaces",
      "ws-1",
      "seeyon-sharing",
    ]);
    expect(sharingKeys.governance("ws-1")).toEqual([
      "workspaces",
      "ws-1",
      "seeyon-sharing",
      "governance",
    ]);
    expect(sharingKeys.policy("ws-1")).toEqual([
      "workspaces",
      "ws-1",
      "seeyon-sharing",
      "policy",
    ]);
    expect(sharingKeys.credentialPolicy("ws-1")).toEqual([
      "workspaces",
      "ws-1",
      "seeyon-sharing",
      "credential-policy",
    ]);
    expect(sharingKeys.shareUsage("ws-1", "agent-1")).toEqual([
      "workspaces",
      "ws-1",
      "seeyon-sharing",
      "share-usage",
      "agent-1",
    ]);
    expect(sharingKeys.credentialUsage("ws-1")).toEqual([
      "workspaces",
      "ws-1",
      "seeyon-sharing",
      "credential-usage",
    ]);
  });
});

describe("credential destination API boundary", () => {
  const usageWire = {
    summary: { tasks: 1, members: 1, variables: 2 },
    entries: [
      {
        used_at: "2026-10-17T01:58:39Z",
        user_id: "user-1",
        user_name: "张文俊",
        agent_id: "agent-1",
        agent_name: "ops-platform",
        publisher_workspace_id: "ws-pub",
        publisher_workspace_name: "zhongduanceshibu",
        variables: ["GITLAB_TOKEN", "OPS_TOKEN"],
        value: "must-not-survive",
      },
    ],
  };

  it("reads the workspace audit without inventing a window", async () => {
    const request = vi
      .spyOn(ApiClient.prototype, "requestJSON")
      .mockResolvedValueOnce(usageWire);
    const usage = await sharingApi.fetchCredentialUsage();
    // No `days` means "server default (30)": sending our own default would
    // fork the documented window from the one the backend clamps.
    expect(request.mock.calls[0]?.[0]).toBe(
      "/api/sharing/credential-usage",
    );
    expect(usage.entries[0]).toMatchObject({
      userId: "user-1",
      agentId: "agent-1",
      publisherWorkspaceName: "zhongduanceshibu",
      variables: ["GITLAB_TOKEN", "OPS_TOKEN"],
    });
    expect(usage.entries[0]).not.toHaveProperty("value");
  });

  it("passes an explicit window through to the server", async () => {
    const request = vi
      .spyOn(ApiClient.prototype, "requestJSON")
      .mockResolvedValueOnce({ summary: {}, entries: [] });
    await sharingApi.fetchCredentialUsage(90);
    expect(request.mock.calls[0]?.[0]).toBe(
      "/api/sharing/credential-usage?days=90",
    );
  });

  it("fails closed when the audit body is malformed", async () => {
    vi.spyOn(ApiClient.prototype, "requestJSON").mockResolvedValueOnce({
      entries: "not-an-array",
    });
    await expect(sharingApi.fetchCredentialUsage()).rejects.toThrow(
      "Invalid credential usage response",
    );
  });
});

describe("dashboard unknown-attribution API boundary", () => {
  it("reads the notice for the same window and project as the cost card", async () => {
    const request = vi
      .spyOn(ApiClient.prototype, "requestJSON")
      .mockResolvedValueOnce({ task_count: 3, input_tokens: 100 });
    const row = await sharingApi.fetchDashboardUsageUnattributed({
      days: 30,
      project_id: "project-1",
      tz: "UTC",
    });
    expect(request.mock.calls[0]?.[0]).toBe(
      "/api/dashboard/usage/unattributed?days=30&project_id=project-1&tz=UTC",
    );
    expect(row).toMatchObject({
      task_count: 3,
      input_tokens: 100,
      output_tokens: 0,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
    });
  });

  it("degrades a malformed notice to zeros instead of failing the page", async () => {
    vi.spyOn(ApiClient.prototype, "requestJSON").mockResolvedValueOnce({
      task_count: "not-a-number",
    });
    await expect(
      sharingApi.fetchDashboardUsageUnattributed({ days: 7, tz: "UTC" }),
    ).resolves.toEqual({
      task_count: 0,
      input_tokens: 0,
      output_tokens: 0,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
    });
  });
});
