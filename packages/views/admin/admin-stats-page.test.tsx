// @vitest-environment jsdom

import { describe, expect, it, vi } from "vitest";
import { screen } from "@testing-library/react";
import type { ReactNode } from "react";
import type {
  AdminAgent,
  AdminRuntime,
  AdminStats,
  AdminUsage,
  AdminUser,
  AdminWorkspace,
} from "@multica/core/admin";
import { renderWithI18n } from "../test/i18n";
import { AdminStatsPage } from "./admin-stats-page";

const mocks = vi.hoisted(() => ({
  usage: null as unknown as AdminUsage,
  stats: null as unknown as AdminStats,
  workspaces: [] as AdminWorkspace[],
  agents: [] as AdminAgent[],
  runtimes: [] as AdminRuntime[],
  users: [] as AdminUser[],
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: (options: { queryKey: readonly unknown[] }) => {
    const key = options.queryKey.join("/");
    if (key.startsWith("admin/workspaces")) {
      return { data: mocks.workspaces, isLoading: false, isError: false };
    }
    if (key.startsWith("admin/agents")) {
      return { data: mocks.agents, isLoading: false, isError: false };
    }
    if (key.startsWith("admin/runtimes")) {
      return { data: mocks.runtimes, isLoading: false, isError: false };
    }
    if (key.startsWith("admin/users")) {
      return { data: mocks.users, isLoading: false, isError: false };
    }
    if (key.startsWith("admin/stats")) {
      return { data: mocks.stats, isLoading: false, isError: false };
    }
    return { data: mocks.usage, isLoading: false, isError: false };
  },
}));

vi.mock("@multica/core/admin", () => ({
  adminUsageOptions: (days: number) => ({ queryKey: ["admin", "usage", days] }),
  adminStatsOptions: (days: number) => ({ queryKey: ["admin", "stats", days] }),
  adminWorkspaceListOptions: () => ({ queryKey: ["admin", "workspaces"] }),
  adminAgentListOptions: () => ({ queryKey: ["admin", "agents"] }),
  adminRuntimeListOptions: () => ({ queryKey: ["admin", "runtimes"] }),
  adminUserListOptions: () => ({ queryKey: ["admin", "users"] }),
}));

vi.mock("@multica/core/paths", () => ({
  paths: {
    admin: () => "/admin",
    adminOverview: () => "/admin/overview",
    adminStats: () => "/admin/stats",
  },
}));

vi.mock("../navigation", () => ({
  AppLink: ({
    children,
    newTabTitle: _newTabTitle,
    ...rest
  }: {
    children?: ReactNode;
    newTabTitle?: string;
  }) => <a {...rest}>{children}</a>,
}));

// recharts needs layout dimensions jsdom does not provide; the report tables
// are what this test covers, so stub the chart wrappers.
vi.mock("./components/usage-charts", () => ({
  UsageGrowthChart: () => null,
  UsageRuntimeChart: () => null,
  UsageTasksChart: () => null,
  UsageThroughputChart: () => null,
  UsageTokensChart: () => null,
}));

function usage(): AdminUsage {
  return {
    range_days: 30,
    generated_at: "2026-02-01T00:00:00Z",
    kpis: {
      tasks: 100,
      failures: 2,
      fail_rate: 0.02,
      runtime_seconds: 3600,
      cost_usd_ticks: 0,
      input_tokens: 0,
      output_tokens: 0,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
      total_tokens: 1234,
      active_workspaces: 3,
      active_users: 5,
      total_workspaces: 4,
      total_users: 8,
      total_issues: 40,
      total_agents: 6,
      total_runtimes: 3,
      online_runtimes: 2,
    },
    trend: [],
    growth: [],
    failure_reasons: [],
    by_workspace: [],
    by_agent: [],
    by_runtime: [],
    by_project: [],
    by_model: [],
    clients: { daily: [], os: [], versions: [] },
    runtime_fleet: [],
    active: {
      dau: 1,
      wau: 2,
      mau: 3,
      prev_week_users: 4,
      returning_users: 2,
      retention_7d: 0.5,
    },
    budget: {
      configured: false,
      monthly_usd_ticks: 0,
      month_to_date_ticks: 0,
      overage_ticks: 0,
      used_fraction: 0,
    },
  };
}

function stats(): AdminStats {
  return {
    range_days: 30,
    generated_at: "2026-02-01T00:00:00Z",
    issue_status: [{ key: "todo", count: 4 }],
    issue_priority: [{ key: "high", count: 2 }],
    throughput: [{ date: "2026-02-01", issues_created: 3, comments: 5 }],
    top_creators: [
      {
        user_id: "u-1",
        name: "Ada",
        email: "ada@example.com",
        issues: 6,
        comments: 9,
      },
    ],
    projects: [
      {
        project_id: "p-1",
        title: "Launch",
        workspace_name: "Acme",
        issues: 8,
        done: 6,
        open: 2,
      },
    ],
    cli_versions: [{ version: "0.4.44", count: 3 }],
  };
}

function workspace(overrides: Partial<AdminWorkspace> = {}): AdminWorkspace {
  return {
    id: "ws-1",
    name: "Acme",
    slug: "acme",
    description: null,
    avatar_url: null,
    issue_prefix: "ACM",
    member_count: 2,
    agent_count: 1,
    issue_count: 5,
    cli_version: null,
    owner_name: "Ada",
    owner_email: "ada@example.com",
    runtime_online_count: 1,
    tasks: 3,
    window_days: 7,
    last_active_at: "2026-02-01T10:00:00Z",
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
    owner_id: "u-1",
    owner_name: "Ada",
    owner_email: "ada@example.com",
    running_count: 1,
    queued_count: 0,
    tasks: 7,
    window_days: 7,
    last_active_at: "2026-02-01T10:00:00Z",
    archived_at: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

function runtime(overrides: Partial<AdminRuntime> = {}): AdminRuntime {
  return {
    id: "rt-1",
    workspace_id: "ws-1",
    workspace_name: "Acme",
    workspace_slug: "acme",
    daemon_id: null,
    name: "Mac",
    custom_name: null,
    runtime_mode: "local",
    provider: "opencode",
    status: "online",
    visibility: "private",
    last_seen_at: "2026-02-01T10:00:00Z",
    created_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

function user(overrides: Partial<AdminUser> = {}): AdminUser {
  return {
    id: "u-1",
    name: "Ada",
    email: "ada@example.com",
    avatar_url: null,
    is_super_admin: true,
    onboarded_at: "2026-01-02T00:00:00Z",
    created_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

function setData() {
  mocks.usage = usage();
  mocks.stats = stats();
  mocks.workspaces = [workspace()];
  mocks.agents = [agent()];
  mocks.runtimes = [runtime()];
  mocks.users = [user()];
}

describe("AdminStatsPage", () => {
  it("renders every report section with attribution", () => {
    setData();

    renderWithI18n(<AdminStatsPage />);

    expect(screen.getByText("Workspace activity ranking")).toBeTruthy();
    expect(screen.getByText("Agent activity ranking")).toBeTruthy();
    expect(screen.getByText("Issue report")).toBeTruthy();
    expect(screen.getByText("Issue status")).toBeTruthy();
    expect(screen.getByText("Project activity ranking")).toBeTruthy();
    expect(screen.getByText("Top contributors")).toBeTruthy();
    expect(screen.getByText("Fleet and clients")).toBeTruthy();
    expect(screen.getByText("CLI versions")).toBeTruthy();
    expect(screen.getByText("Usage report")).toBeTruthy();
    // Owner attribution shows on the workspace and agent rankings.
    expect(screen.getAllByText("Ada").length).toBeGreaterThanOrEqual(2);
  });

  it("keeps the scroll container from shrinking (and clipping) the cards", () => {
    setData();
    const { container } = renderWithI18n(<AdminStatsPage />);
    // <Card> is overflow-hidden, so inside a `flex h-svh flex-col` root the
    // tallest cards collapse to their padding without this guard. jsdom cannot
    // measure the collapse, so the class itself is the regression tripwire.
    expect(container.firstElementChild?.className).toContain("[&>*]:shrink-0");
  });

  it("paginates the rankings, 10 rows per page by default", () => {
    setData();
    mocks.workspaces = Array.from({ length: 25 }, (_, i) =>
      workspace({
        id: `w-${i + 1}`,
        name: `W${String(i + 1).padStart(2, "0")}`,
        slug: `w-${i + 1}`,
      }),
    );
    mocks.agents = [];

    renderWithI18n(<AdminStatsPage />);

    // Page 1 shows the first ten and reports the full total.
    expect(screen.getByText("W01")).toBeTruthy();
    expect(screen.queryByText("W11")).toBeNull();
    expect(screen.getByText("1–10 of 25")).toBeTruthy();
  });

  it("ranks the busier workspace above the quieter one", () => {
    setData();
    mocks.workspaces = [
      workspace({
        id: "quiet",
        name: "Quiet",
        slug: "quiet",
        tasks: 0,
        runtime_online_count: 0,
        agent_count: 0,
        member_count: 0,
        owner_name: null,
        owner_email: null,
      }),
      workspace({ id: "busy", name: "Busy", slug: "busy", tasks: 10 }),
    ];
    mocks.agents = [];

    renderWithI18n(<AdminStatsPage />);

    const busy = screen.getByText("Busy");
    const quiet = screen.getByText("Quiet");
    expect(
      busy.compareDocumentPosition(quiet) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });
});
