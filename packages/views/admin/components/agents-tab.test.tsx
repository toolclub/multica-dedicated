// @vitest-environment jsdom

import { describe, expect, it, vi } from "vitest";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import type { AdminAgent } from "@multica/core/admin";
import { renderWithI18n } from "../../test/i18n";
import { AgentsTab } from "./agents-tab";

const mocks = vi.hoisted(() => ({
  agents: [] as AdminAgent[],
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: () => ({ data: mocks.agents, isLoading: false, isError: false }),
}));

vi.mock("@multica/core/admin", () => ({
  adminAgentListOptions: () => ({ queryKey: ["admin", "agents"] }),
}));

vi.mock("@multica/core/paths", () => ({
  paths: {
    workspace: () => ({ agentDetail: (id: string) => `/test-ws/agents/${id}` }),
  },
}));

vi.mock("../../navigation", () => ({
  AppLink: ({
    children,
    newTabTitle: _newTabTitle,
    ...rest
  }: {
    children?: ReactNode;
    newTabTitle?: string;
  }) => <a {...rest}>{children}</a>,
}));

function agent(overrides: Partial<AdminAgent> = {}): AdminAgent {
  return {
    id: "ag-1",
    name: "Reviewer",
    workspace_id: "ws-1",
    workspace_name: "Acme",
    workspace_slug: "acme",
    runtime_mode: "local",
    provider: "claude",
    status: "working",
    runtime_status: "online",
    last_seen_at: "2026-01-01T00:00:00Z",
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

describe("AgentsTab", () => {
  it("shows the agent's workspace, runtime status and activity", () => {
    mocks.agents = [
      agent({
        running_count: 1,
        queued_count: 2,
        tasks: 9,
        last_active_at: "2026-02-01T10:00:00Z",
      }),
    ];
    const { container } = renderWithI18n(<AgentsTab />);

    const row = container.querySelector("tbody tr");
    expect(row).not.toBeNull();
    const cells = within(row as HTMLElement);
    expect(cells.getByText("Reviewer")).toBeTruthy();
    expect(cells.getByText("Acme")).toBeTruthy();
    // The status badge, not the filter chip, carries "Online".
    expect(cells.getByText("Online")).toBeTruthy();
    // Workload renders as "running / queued" across two spans.
    expect(row?.textContent).toContain("1 / 2");
    expect(cells.getByText("9")).toBeTruthy();
  });

  it("drills through to the agent detail page in its workspace", () => {
    mocks.agents = [agent()];
    const { container } = renderWithI18n(<AgentsTab />);

    const link = container.querySelector('a[href="/test-ws/agents/ag-1"]');
    expect(link).not.toBeNull();
  });

  it("filters to offline agents", async () => {
    const user = userEvent.setup();
    mocks.agents = [
      agent({ id: "ag-1", name: "Online Bot", runtime_status: "online" }),
      agent({ id: "ag-2", name: "Offline Bot", runtime_status: "offline" }),
    ];
    renderWithI18n(<AgentsTab />);

    await user.click(screen.getByRole("button", { name: "Offline" }));

    expect(screen.getByText("Offline Bot")).toBeTruthy();
    expect(screen.queryByText("Online Bot")).toBeNull();
  });
});
