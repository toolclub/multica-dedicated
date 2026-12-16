// @vitest-environment jsdom

import { describe, expect, it, vi } from "vitest";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import type { AdminWorkspace } from "@multica/core/admin";
import { renderWithI18n } from "../../test/i18n";
import { WorkspacesTab } from "./workspaces-tab";

const mocks = vi.hoisted(() => ({
  workspaces: [] as AdminWorkspace[],
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: () => ({ data: mocks.workspaces, isLoading: false, isError: false }),
}));

vi.mock("@multica/core/admin", () => ({
  adminWorkspaceListOptions: () => ({ queryKey: ["admin", "workspaces"] }),
}));

vi.mock("@multica/core/paths", () => ({
  paths: { workspace: () => ({ issues: () => "/test-workspace/issues" }) },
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

vi.mock("../../workspace/workspace-avatar", () => ({
  WorkspaceAvatar: () => <span data-testid="workspace-avatar" />,
}));

function workspace(overrides: Partial<AdminWorkspace> = {}): AdminWorkspace {
  return {
    id: "ws-1",
    name: "Acme",
    slug: "acme",
    description: null,
    avatar_url: null,
    issue_prefix: "ACM",
    member_count: 3,
    agent_count: 1,
    issue_count: 5,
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

describe("WorkspacesTab", () => {
  it("shows the CLI version and owner of each workspace", () => {
    mocks.workspaces = [
      workspace({
        cli_version: "0.4.44-ldap.20260923.11",
        owner_name: "Ada Lovelace",
        owner_email: "ada@example.com",
      }),
    ];
    renderWithI18n(<WorkspacesTab />);

    expect(screen.getByText("CLI version")).toBeTruthy();
    expect(screen.getByText("0.4.44-ldap.20260923.11")).toBeTruthy();
    expect(screen.getByText("Owner")).toBeTruthy();
    expect(screen.getByText("Ada Lovelace")).toBeTruthy();
    expect(screen.getByText("ada@example.com")).toBeTruthy();
    // The creator column was removed — only one attribution column remains.
    expect(screen.queryByText("Creator")).toBeNull();
  });

  it("renders an em dash when a workspace has no runtime, owner or activity yet", () => {
    mocks.workspaces = [workspace()];
    renderWithI18n(<WorkspacesTab />);

    // CLI version, owner and last-active each degrade to an em dash.
    expect(screen.getAllByText("—")).toHaveLength(3);
  });

  it("offers a selectable task window", () => {
    mocks.workspaces = [workspace()];
    renderWithI18n(<WorkspacesTab />);

    expect(screen.getByText("Task window")).toBeTruthy();
    expect(screen.getByRole("button", { name: "30d" })).toBeTruthy();
  });

  it("filters workspaces by owner", async () => {
    const user = userEvent.setup();
    mocks.workspaces = [
      workspace({ id: "ws-1", name: "Acme" }),
      workspace({ id: "ws-2", name: "Globex", owner_name: "Ada Lovelace" }),
    ];
    renderWithI18n(<WorkspacesTab />);

    await user.type(screen.getByPlaceholderText("Search workspaces"), "ada");

    expect(screen.getByText("Globex")).toBeTruthy();
    expect(screen.queryByText("Acme")).toBeNull();
  });
});
