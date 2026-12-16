// @vitest-environment node
import { describe, expect, it } from "vitest";
import { z } from "zod";
import {
  DashboardUsageByAgentListSchema,
  DashboardUsageDailyListSchema,
} from "../../api/schemas";
import {
  dashboardUsageUnattributedSchema,
  seeyonDashboardSharedUsageShape,
} from "./dashboard-schema";
import {
  credentialSharingPolicySchema,
  credentialSurfaceSchema,
  credentialUsageResponseSchema,
  foreignAgentPolicySchema,
  governanceEntrySchema,
  policyUpdateResultSchema,
  publisherShareUsageSchema,
  readMemberShareState,
  shareDecisionSchema,
} from "./schema";

// Wire fixture mirroring contract 1 of
// `changes/archive/2026-10-17-agent-sharing-governance/api-contract.md`.
const wire = {
  agent_id: "agent-1",
  name: "ops-platform",
  is_builtin: false,
  source_workspace_id: "ws-src",
  source_workspace_name: "zhongduanceshibu",
  shared_by: "user-1",
  shared_by_name: "张文俊",
  created_at: "2026-10-01T08:00:00Z",
  status: "active",
  decided_by: null,
  decided_by_name: null,
  decided_at: null,
  usage: {
    calls: 59,
    last_used_at: "2026-10-16T07:58:00Z",
    last_failure_reason: "agent_error.provider_network",
  },
  required_variables: ["OPS_TOKEN"],
  configured_variable_users: 5,
  credential_surface: [
    {
      address: "https://ops-platform.example.invalid/api/v1/mcp/",
      injection: "header Authorization",
      names: ["OPS_TOKEN"],
      deployment: false,
    },
  ],
};

describe("governance contract parsing", () => {
  it("falls back to the documented default for unknown server enums", () => {
    // A status this client predates must not hide the row's governance
    // actions; the server's own default for the column is `active`.
    const entry = governanceEntrySchema.parse({
      ...wire,
      status: "quarantined_by_future_release",
    });
    expect(entry.status).toBe("active");
    expect(governanceEntrySchema.parse({ ...wire, status: "rejected" }).status).toBe(
      "rejected",
    );

    expect(
      foreignAgentPolicySchema.parse({ policy: "instance_override" }).policy,
    ).toBe("allow");
    expect(foreignAgentPolicySchema.parse({}).policy).toBe("allow");
    expect(policyUpdateResultSchema.parse({ policy: "deny" }).policy).toBe("deny");

    // US-2: a mode this client predates is off, matching the server default.
    expect(
      credentialSharingPolicySchema.parse({ mode: "sometimes" }).mode,
    ).toBe("off");
    expect(credentialSharingPolicySchema.parse({}).mode).toBe("off");
    expect(
      credentialSharingPolicySchema.parse({ mode: "required" }).mode,
    ).toBe("required");

    expect(
      publisherShareUsageSchema.parse({ workspace_id: "ws", status: "paused" })
        .status,
    ).toBe("active");
    // COST-10: a target workspace whose share row is gone carries "revoked",
    // which is a publisher-summary value rather than a share-table status.
    expect(
      publisherShareUsageSchema.parse({ workspace_id: "ws", status: "revoked" })
        .status,
    ).toBe("revoked");
    expect(
      shareDecisionSchema.parse({
        agent_id: "agent-1",
        workspace_id: "ws-rx",
        status: "weird",
      }).status,
    ).toBe("active");

    // Credential-surface fields degrade field by field, never as a whole row.
    expect(credentialSurfaceSchema.parse({ deployment: "yes" })).toEqual({
      address: "",
      injection: "",
      names: [],
      deployment: false,
    });
  });

  it("defaults absent optional fields instead of failing the response", () => {
    const entry = governanceEntrySchema.parse({
      agent_id: "agent-2",
      name: "ops-platform",
      source_workspace_id: "ws-src",
      source_workspace_name: "zhongduanceshibu",
      created_at: "2026-10-01T08:00:00Z",
      status: "rejected",
    });
    expect(entry).toMatchObject({
      agentId: "agent-2",
      isBuiltin: false,
      sharedBy: null,
      sharedByName: null,
      decidedAt: null,
      requiredVariables: [],
      credentialSurface: [],
      // Absent is not zero: the list must not claim nobody configured it.
      configuredVariableUsers: null,
      usage: { calls: 0, lastUsedAt: null, lastFailureAt: null, lastFailureReason: null },
    });

    const policy = policyUpdateResultSchema.parse({ policy: "deny" });
    expect(policy).toMatchObject({
      applied: false,
      affectedAgents: [],
      affectedAutomations: [],
    });

    expect(
      policyUpdateResultSchema.parse({
        policy: "deny",
        applied: true,
        affected_agents: [{ agent_id: "a", name: "ops" }],
        affected_automations: [{ kind: "autopilot", id: "p1", name: "巡检" }],
      }),
    ).toMatchObject({
      applied: true,
      affectedAgents: [{ agentId: "a", name: "ops", sourceWorkspaceName: "" }],
      affectedAutomations: [{ kind: "autopilot", id: "p1", name: "巡检" }],
    });
  });

  it("normalizes the wire names the UI reads", () => {
    const entry = governanceEntrySchema.parse(wire);
    expect(entry).toMatchObject({
      agentId: "agent-1",
      sourceWorkspaceName: "zhongduanceshibu",
      sharedByName: "张文俊",
      usage: {
        calls: 59,
        lastUsedAt: "2026-10-16T07:58:00Z",
        lastFailureReason: "agent_error.provider_network",
      },
      configuredVariableUsers: 5,
      credentialSurface: [
        {
          address: "https://ops-platform.example.invalid/api/v1/mcp/",
          injection: "header Authorization",
          names: ["OPS_TOKEN"],
          deployment: false,
        },
      ],
    });
  });

  it("keeps non-object usage out of the parsed entry", () => {
    expect(
      governanceEntrySchema.parse({ ...wire, usage: "unknown" }).usage,
    ).toEqual({
      calls: 0,
      lastUsedAt: null,
      lastFailureAt: null,
      lastFailureReason: null,
    });
  });
});

describe("publisher share usage cost attribution", () => {
  it("keeps an absent amount distinguishable from a real zero", () => {
    // The server omits the money fields for a caller who may see usage but not
    // money (a plain member who owns the agent). `undefined` must mean "not
    // visible", otherwise the UI would render $0.00 as a fact.
    const row = publisherShareUsageSchema.parse({
      workspace_id: "ws-rx",
      status: "active",
      calls: 3,
      input_tokens: 1_200,
      output_tokens: 300,
    });
    expect(row).toMatchObject({
      workspaceId: "ws-rx",
      inputTokens: 1_200,
      outputTokens: 300,
      cacheReadTokens: 0,
      cacheWriteTokens: 0,
    });
    expect(row.costUsdTicks).toBeUndefined();
    expect(row.uncostedInputTokens).toBeUndefined();
  });

  it("passes the tokens and the full cost split through", () => {
    const row = publisherShareUsageSchema.parse({
      workspace_id: "ws-rx",
      status: "active",
      calls: 3,
      input_tokens: 1_200,
      output_tokens: 300,
      cache_read_tokens: 10,
      cache_write_tokens: 5,
      cost_usd_ticks: 2_500_000_000,
      uncosted_input_tokens: 100,
      uncosted_output_tokens: 20,
      uncosted_cache_read_tokens: 1,
      uncosted_cache_write_tokens: 2,
    });
    expect(row).toMatchObject({
      inputTokens: 1_200,
      outputTokens: 300,
      cacheReadTokens: 10,
      cacheWriteTokens: 5,
      costUsdTicks: 2_500_000_000,
      uncostedInputTokens: 100,
      uncostedOutputTokens: 20,
      uncostedCacheReadTokens: 1,
      uncostedCacheWriteTokens: 2,
    });
  });
});

describe("credential destination contract", () => {
  const wireEntry = {
    used_at: "2026-10-17T01:58:39Z",
    user_id: "user-1",
    user_name: "张文俊",
    agent_id: "agent-1",
    agent_name: "ops-platform",
    publisher_workspace_id: "ws-pub",
    publisher_workspace_name: "zhongduanceshibu",
    variables: ["GITLAB_TOKEN", "OPS_TOKEN"],
    // Fields the server never sends; a future backend must not smuggle a
    // value or task content onto the typed row.
    value: "super-secret-value",
    task_id: "task-1",
  };

  it("normalizes the wire names and strips everything the contract omits", () => {
    const parsed = credentialUsageResponseSchema.parse({
      summary: { tasks: 1, members: 1, variables: 2 },
      entries: [wireEntry],
    });
    expect(parsed.summary).toEqual({ tasks: 1, members: 1, variables: 2 });
    expect(parsed.entries[0]).toEqual({
      usedAt: "2026-10-17T01:58:39Z",
      userId: "user-1",
      userName: "张文俊",
      agentId: "agent-1",
      agentName: "ops-platform",
      publisherWorkspaceId: "ws-pub",
      publisherWorkspaceName: "zhongduanceshibu",
      variables: ["GITLAB_TOKEN", "OPS_TOKEN"],
    });
    expect(parsed.entries[0]).not.toHaveProperty("value");
    expect(parsed.entries[0]).not.toHaveProperty("task_id");
  });

  it("degrades optional display fields but rejects a row without ids", () => {
    const parsed = credentialUsageResponseSchema.parse({
      summary: {},
      entries: [
        {
          agent_id: "agent-2",
          user_id: "user-2",
          user_name: null,
          variables: null,
        },
      ],
    });
    expect(parsed.summary).toEqual({ tasks: 0, members: 0, variables: 0 });
    expect(parsed.entries[0]).toMatchObject({
      userName: null,
      agentName: "",
      publisherWorkspaceName: "",
      variables: [],
    });
    // An entry with no agent id cannot be rendered or deduplicated.
    expect(
      credentialUsageResponseSchema.safeParse({ summary: {}, entries: [{}] })
        .success,
    ).toBe(false);
  });

  it("rejects a malformed envelope instead of reporting an empty audit", () => {
    // A body without `entries` must not read as "nobody sent anything"; the
    // API layer turns this into a visible error (AC5).
    expect(
      credentialUsageResponseSchema.safeParse({ summary: { tasks: 0 } }).success,
    ).toBe(false);
    expect(credentialUsageResponseSchema.safeParse({}).success).toBe(false);
  });
});

describe("member-side share projection", () => {
  it("treats absent fields as available", () => {
    expect(readMemberShareState({})).toEqual({
      status: "available",
      reason: null,
      reasonNames: [],
      actionable: false,
      reasonAt: null,
    });
    expect(
      readMemberShareState({ seeyon_share_status: null, seeyon_share_reason: null })
        .status,
    ).toBe("available");
  });

  it("falls back for unknown enum values", () => {
    expect(
      readMemberShareState({ seeyon_share_status: "paused" }).status,
    ).toBe("available");
    expect(
      readMemberShareState({ seeyon_share_status: "unavailable" }).reason,
    ).toBeNull();
    expect(
      readMemberShareState({
        seeyon_share_status: "unavailable",
        seeyon_share_reason: "quota_exhausted",
      }),
    ).toEqual({
      status: "unavailable",
      reason: null,
      reasonNames: [],
      actionable: false,
      reasonAt: null,
    });
  });

  it("re-derives status from the reason when the status is unknown", () => {
    expect(
      readMemberShareState({
        seeyon_share_reason: "share_rejected",
        seeyon_share_reason_names: ["OPS_TOKEN"],
      }),
    ).toEqual({
      status: "rejected",
      reason: "share_rejected",
      reasonNames: ["OPS_TOKEN"],
      actionable: false,
      reasonAt: null,
    });
    expect(
      readMemberShareState({ seeyon_share_reason: "runtime_unavailable" }).status,
    ).toBe("unavailable");
  });

  it("lists only usable variable names and reports actionability", () => {
    expect(
      readMemberShareState({
        seeyon_share_status: "unavailable",
        seeyon_share_reason: "missing_variables",
        seeyon_share_reason_names: ["OPS_TOKEN", "", null as unknown as string, 7 as unknown as string],
        seeyon_share_actionable: true,
      }),
    ).toEqual({
      status: "unavailable",
      reason: "missing_variables",
      reasonNames: ["OPS_TOKEN"],
      actionable: true,
      reasonAt: null,
    });
  });

  it("carries the last relevant run time (FR9) and ignores junk", () => {
    expect(
      readMemberShareState({
        seeyon_share_status: "unavailable",
        seeyon_share_reason: "runtime_unavailable",
        seeyon_share_reason_at: "2026-10-16T07:58:00Z",
      }).reasonAt,
    ).toBe("2026-10-16T07:58:00Z");
    expect(
      readMemberShareState({
        seeyon_share_reason_at: 42 as unknown as string,
      }).reasonAt,
    ).toBeNull();
  });
});

describe("dashboard cost attribution contract", () => {
  it("defaults the shared-usage fragment to zero", () => {
    // The fragment is spread into the community row schemas; a backend that
    // predates cost attribution sends no shared segment, which is exactly 0.
    expect(z.object(seeyonDashboardSharedUsageShape).parse({})).toEqual({
      shared_task_count: 0,
      shared_input_tokens: 0,
      shared_output_tokens: 0,
      shared_cache_read_tokens: 0,
      shared_cache_write_tokens: 0,
    });
  });

  it("defaults unattributed usage to zeros without inventing an amount", () => {
    // COST-9: no amount field exists by contract — unknown attribution has
    // nobody to charge.
    const zeros = dashboardUsageUnattributedSchema.parse({});
    expect(zeros).toEqual({
      task_count: 0,
      input_tokens: 0,
      output_tokens: 0,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
    });

    const parsed = dashboardUsageUnattributedSchema.parse({
      task_count: 3,
      input_tokens: 100,
      output_tokens: 10,
      cache_read_tokens: 1,
      cache_write_tokens: 2,
      cost_usd_ticks: 9_999,
    });
    expect(parsed.task_count).toBe(3);
    expect(parsed.input_tokens).toBe(100);
    // Unknown keys are stripped, so a newer backend cannot smuggle a money
    // field onto the typed response.
    expect(parsed).not.toHaveProperty("cost_usd_ticks");
  });
});

describe("shared-usage segment spread into the community usage rows", () => {
  it("defaults the shared-usage segment to 0 for backends predating cost attribution", () => {
    // A server that predates cost attribution has no shared segment at all: it
    // charged every run to the usage workspace. Defaulting to 0 keeps "hide
    // the shared badge" a plain `> 0` and never drops a row.
    const daily = DashboardUsageDailyListSchema.parse([
      { date: "2026-05-19", model: "claude-opus-4-7" },
    ])[0];
    expect(daily?.shared_task_count).toBe(0);
    expect(daily?.shared_input_tokens).toBe(0);
    expect(daily?.shared_output_tokens).toBe(0);
    expect(daily?.shared_cache_read_tokens).toBe(0);
    expect(daily?.shared_cache_write_tokens).toBe(0);

    const byAgent = DashboardUsageByAgentListSchema.parse([
      { model: "claude-opus-4-7" },
    ])[0];
    expect(byAgent?.shared_task_count).toBe(0);
    expect(byAgent?.shared_input_tokens).toBe(0);
  });

  it("passes the shared-usage segment through instead of folding it into usage", () => {
    const row = DashboardUsageDailyListSchema.parse([
      {
        date: "2026-05-19",
        model: "claude-opus-4-7",
        input_tokens: 1_000,
        shared_task_count: 4,
        shared_input_tokens: 3_000,
        shared_output_tokens: 1_500,
        shared_cache_read_tokens: 400,
        shared_cache_write_tokens: 100,
      },
    ])[0];
    // Kept separate from input_tokens: the server's usage totals already
    // include shared runs, so adding the shared segment on top would
    // double-count them.
    expect(row?.input_tokens).toBe(1_000);
    expect(row?.shared_task_count).toBe(4);
    expect(row?.shared_input_tokens).toBe(3_000);
    expect(row?.shared_output_tokens).toBe(1_500);
    expect(row?.shared_cache_read_tokens).toBe(400);
    expect(row?.shared_cache_write_tokens).toBe(100);
  });
});
