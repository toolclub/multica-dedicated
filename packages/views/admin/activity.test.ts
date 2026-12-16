import { describe, expect, it } from "vitest";
import type { AdminAgent, AdminWorkspace } from "@multica/core/admin";
import {
  activityFraction,
  agentActivityScore,
  distribution,
  rankAgents,
  rankWorkspaces,
  workspaceActivityScore,
} from "./activity";

function workspace(overrides: Partial<AdminWorkspace> = {}): AdminWorkspace {
  return {
    id: "ws-1",
    name: "Acme",
    slug: "acme",
    description: null,
    avatar_url: null,
    issue_prefix: "ACM",
    member_count: 0,
    agent_count: 0,
    issue_count: 0,
    cli_version: null,
    owner_name: null,
    owner_email: null,
    runtime_online_count: 0,
    tasks: 0,
    window_days: 7,
    last_active_at: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

function agent(overrides: Partial<AdminAgent> = {}): AdminAgent {
  return {
    id: "ag-1",
    name: "Reviewer",
    workspace_id: "ws-1",
    workspace_name: "Acme",
    workspace_slug: "acme",
    runtime_mode: "local",
    provider: "claude",
    status: "idle",
    runtime_status: "online",
    last_seen_at: null,
    owner_id: null,
    owner_name: null,
    owner_email: null,
    running_count: 0,
    queued_count: 0,
    tasks: 0,
    window_days: 7,
    last_active_at: null,
    archived_at: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

describe("workspaceActivityScore", () => {
  it("weights recent tasks above roster size", () => {
    const busy = workspace({ tasks: 10 });
    const big = workspace({ member_count: 20, agent_count: 10 });
    expect(workspaceActivityScore(busy)).toBeGreaterThan(
      workspaceActivityScore(big),
    );
  });

  it("counts online runtimes, agents and members", () => {
    expect(
      workspaceActivityScore(
        workspace({ runtime_online_count: 2, agent_count: 1, member_count: 3 }),
      ),
    ).toBe(2 * 3 + 1 + 3);
  });
});

describe("agentActivityScore", () => {
  it("treats queued work as activity", () => {
    expect(agentActivityScore(agent({ queued_count: 4 }))).toBe(4);
  });
});

describe("rankWorkspaces", () => {
  it("orders by activity and does not mutate the input", () => {
    const list = [
      workspace({ id: "a", name: "A", tasks: 1 }),
      workspace({ id: "b", name: "B", tasks: 9 }),
      workspace({ id: "c", name: "C", tasks: 5 }),
    ];
    const ranked = rankWorkspaces(list);
    expect(ranked.map((ws) => ws.id)).toEqual(["b", "c", "a"]);
    expect(list.map((ws) => ws.id)).toEqual(["a", "b", "c"]);
  });

  it("breaks score ties by most recent activity", () => {
    const list = [
      workspace({ id: "old", tasks: 3, last_active_at: "2026-01-01T00:00:00Z" }),
      workspace({ id: "new", tasks: 3, last_active_at: "2026-02-01T00:00:00Z" }),
    ];
    expect(rankWorkspaces(list).map((ws) => ws.id)).toEqual(["new", "old"]);
  });
});

describe("rankAgents", () => {
  it("ranks by tasks, then workload, then recency", () => {
    const list = [
      agent({ id: "idle", tasks: 0 }),
      agent({ id: "queued", tasks: 0, queued_count: 2 }),
      agent({ id: "busy", tasks: 4 }),
    ];
    expect(rankAgents(list).map((a) => a.id)).toEqual(["busy", "queued", "idle"]);
  });
});

describe("activityFraction", () => {
  it("normalises against the busiest row and clamps", () => {
    expect(activityFraction(0, 10)).toBe(0);
    expect(activityFraction(5, 10)).toBe(0.5);
    expect(activityFraction(20, 10)).toBe(1);
    expect(activityFraction(1, 0)).toBe(0);
  });
});

describe("distribution", () => {
  it("groups, drops empty keys and sorts by count then key", () => {
    const rows = [
      { provider: "claude" },
      { provider: "codex" },
      { provider: "claude" },
      { provider: "" },
      { provider: "codex" },
      { provider: "claude" },
    ];
    expect(distribution(rows, (row) => row.provider)).toEqual([
      { key: "claude", count: 3 },
      { key: "codex", count: 2 },
    ]);
  });
});
