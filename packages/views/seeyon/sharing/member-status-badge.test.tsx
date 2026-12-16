import { describe, expect, it, vi } from "vitest";
import { screen } from "@testing-library/react";
import type { Agent } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    settings: () => "/acme/settings",
  }),
}));

import { MemberStatusBadge } from "./member-status-badge";

const navigation: NavigationAdapter = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  pathname: "/acme/agents",
  searchParams: new URLSearchParams(),
  hash: "",
  getShareableUrl: (path) => `https://multica.example${path}`,
  openInNewTab: vi.fn(),
};

function makeAgent(overrides: Partial<Agent> = {}): Agent {
  return {
    id: "agent-1",
    workspace_id: "ws-1",
    runtime_id: "runtime-1",
    name: "ops-platform",
    description: "",
    instructions: "",
    avatar_url: null,
    runtime_mode: "local",
    runtime_config: {},
    custom_args: [],
    visibility: "workspace",
    permission_mode: "public_to",
    invocation_targets: [{ target_type: "workspace", target_id: null }],
    status: "idle",
    max_concurrent_tasks: 1,
    model: "",
    owner_id: "user-2",
    skills: [],
    created_at: "2026-05-28T00:00:00Z",
    updated_at: "2026-05-28T00:00:00Z",
    archived_at: null,
    archived_by: null,
    workspace_name: "zhongduanceshibu",
    shared_by: "user-3",
    ...overrides,
  } as Agent;
}

function mount(agent: Agent) {
  return renderWithI18n(
    <NavigationProvider value={navigation}>
      <MemberStatusBadge agent={agent} />
    </NavigationProvider>,
  );
}

describe("MemberStatusBadge", () => {
  it("stays out of the way for an agent that is available by default", () => {
    mount(makeAgent());
    expect(screen.queryByTestId("member-status-badge")).not.toBeInTheDocument();
    expect(screen.queryByTestId("member-status-reason")).not.toBeInTheDocument();
    // An unknown status is not an unavailability: absent means available.
    mount(makeAgent({ seeyon_share_status: undefined }));
    expect(screen.queryByTestId("member-status-badge")).not.toBeInTheDocument();
  });

  it("names a rejection without pretending the member can fix it alone", () => {
    mount(
      makeAgent({
        seeyon_share_status: "rejected",
        seeyon_share_reason: "share_rejected",
      }),
    );
    expect(screen.getByTestId("member-status-badge")).toHaveTextContent(
      "Rejected here",
    );
    expect(screen.getByTestId("member-status-reason")).toHaveTextContent(
      "Rejected here",
    );
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });

  it("lists the missing variables and links to My variables", () => {
    mount(
      makeAgent({
        seeyon_share_status: "unavailable",
        seeyon_share_reason: "missing_variables",
        seeyon_share_reason_names: ["OPS_TOKEN"],
        seeyon_share_actionable: true,
      }),
    );
    expect(screen.getByTestId("member-status-badge")).toHaveTextContent(
      "Unavailable",
    );
    const reason = screen.getByTestId("member-status-reason");
    expect(reason).toHaveTextContent("Configure first");
    expect(reason).toHaveTextContent("OPS_TOKEN");
    const link = screen.getByRole("link", { name: /My variables/ });
    expect(link).toHaveAttribute(
      "href",
      "https://multica.example/acme/settings?tab=variables",
    );
  });

  it("keeps the publisher-side causes non-actionable", () => {
    mount(
      makeAgent({
        seeyon_share_status: "unavailable",
        seeyon_share_reason: "runtime_unavailable",
      }),
    );
    expect(screen.getByTestId("member-status-reason")).toHaveTextContent(
      "The publisher can't run it right now. Contact the publisher.",
    );
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });

  it("still explains an unknown reason instead of showing a bare failure", () => {
    mount(
      makeAgent({
        seeyon_share_status: "unavailable",
        seeyon_share_reason: "quota_exhausted" as never,
      }),
    );
    expect(screen.getByTestId("member-status-badge")).toHaveTextContent(
      "Unavailable",
    );
    expect(screen.getByTestId("member-status-reason")).toHaveTextContent(
      "Can't be called right now. Contact the publisher.",
    );
  });

  it("says when the most recent relevant run happened (FR9)", () => {
    mount(
      makeAgent({
        seeyon_share_status: "unavailable",
        seeyon_share_reason: "runtime_unavailable",
        seeyon_share_reason_at: "2026-10-16T07:58:00Z",
      }),
    );
    expect(screen.getByTestId("member-status-reason-at")).toBeInTheDocument();
  });

  it("omits the timestamp when there has been no run", () => {
    mount(
      makeAgent({
        seeyon_share_status: "unavailable",
        seeyon_share_reason: "runtime_unavailable",
      }),
    );
    expect(
      screen.queryByTestId("member-status-reason-at"),
    ).not.toBeInTheDocument();
  });

  it("never renders the call counts or the credential surface", () => {
    mount(
      makeAgent({
        seeyon_share_status: "unavailable",
        seeyon_share_reason: "policy_deny",
      }),
    );
    expect(screen.getByTestId("member-status-reason")).toHaveTextContent(
      "This workspace blocks foreign agents",
    );
    expect(screen.queryByTestId("credential-surface")).not.toBeInTheDocument();
  });
});
