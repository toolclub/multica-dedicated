import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { Agent } from "@multica/core/types";
import { sharingKeys } from "@multica/core/seeyon/sharing";
import { renderWithI18n } from "../../../test/i18n";

// The mount gate is the regression: revoking the only share deletes the live
// row, and the history block must still appear when the share-usage API
// returns a `revoked` entry. Rendering the whole section (rather than the
// summary in isolation) is the only way to prove the gate actually opens.
const requestJSON = vi.hoisted(() =>
  vi.fn<(path: string, init?: RequestInit) => Promise<unknown>>(),
);
const listAgentShares = vi.hoisted(() =>
  vi.fn<(agentId: string) => Promise<unknown[]>>(),
);
const deleteAgentShare = vi.hoisted(() =>
  vi.fn<(agentId: string, workspaceId: string) => Promise<unknown>>(),
);
const roleRef = vi.hoisted(() => ({
  current: "owner" as "owner" | "admin" | "member",
}));

vi.mock("@multica/core/api", async () => {
  const actual =
    await vi.importActual<typeof import("@multica/core/api")>(
      "@multica/core/api",
    );
  return { ...actual, api: { requestJSON, listAgentShares, deleteAgentShare } };
});
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ role: roleRef.current, isLoading: false }),
}));
vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));
vi.mock("@multica/core/workspace/queries", () => ({
  workspaceKeys: {
    agents: (workspaceId: string) => ["workspaces", workspaceId, "agents"],
  },
  workspaceListOptions: () => ({
    queryKey: ["workspaces", "list", "agent-sharing-section-test"],
    queryFn: async () => [],
  }),
}));
vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "user-owner" } };
  const useAuthStore = (selector?: (s: typeof state) => unknown) =>
    selector ? selector(state) : state;
  useAuthStore.getState = () => state;
  return { useAuthStore };
});

import { AgentSharingSection } from "./agent-sharing-section";

function makeAgent(overrides: Partial<Agent> = {}): Agent {
  return {
    id: "agent-1",
    workspace_id: "ws-1",
    name: "ops-platform",
    owner_id: "user-owner",
    ...overrides,
  } as Agent;
}

const revokedEntry = {
  workspace_id: "ws-recv",
  workspace_name: "comi-app",
  status: "revoked",
  calls: 3,
  last_used_at: "2026-10-16T07:58:00Z",
  last_failure_at: null,
  last_failure_reason: null,
  input_tokens: 1_000,
  output_tokens: 100,
  cache_read_tokens: 0,
  cache_write_tokens: 0,
  cost_usd_ticks: 2_500_000_000,
  uncosted_input_tokens: 0,
  uncosted_output_tokens: 0,
  uncosted_cache_read_tokens: 0,
  uncosted_cache_write_tokens: 0,
};

const activeEntry = { ...revokedEntry, status: "active" };

function mount(
  agent: Agent,
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } }),
) {
  const view = renderWithI18n(
    <QueryClientProvider client={client}>
      <AgentSharingSection agent={agent} />
    </QueryClientProvider>,
  );
  return { ...view, client };
}

beforeEach(() => {
  requestJSON.mockReset();
  listAgentShares.mockReset();
  deleteAgentShare.mockReset();
  listAgentShares.mockResolvedValue([]);
  deleteAgentShare.mockResolvedValue(undefined);
  roleRef.current = "owner";
});

describe("AgentSharingSection — publisher usage mount gate", () => {
  it("shows the history block after the only live share was revoked", async () => {
    requestJSON.mockResolvedValue({ entries: [revokedEntry] });
    mount(makeAgent());

    // Zero live shares ("Not shared with any workspace yet.") and yet the
    // summary block appears because the API has an ended target row.
    expect(await screen.findByTestId("publisher-share-usage")).toBeInTheDocument();
    const row = await screen.findByTestId("publisher-share-usage-row");
    expect(row.textContent).toContain("Ended");
    expect(row.textContent).toContain("$0.25");
  });

  it("does not render an empty block when there is no live share and no history", async () => {
    requestJSON.mockResolvedValue({ entries: [] });
    mount(makeAgent());

    // One probe is required to discover whether history exists; with an empty
    // answer the block stays absent instead of showing an empty title.
    await waitFor(() => expect(requestJSON).toHaveBeenCalledTimes(1));
    expect(
      screen.queryByTestId("publisher-share-usage"),
    ).not.toBeInTheDocument();
  });

  it("does not mount the publisher block for a foreign agent", async () => {
    mount(makeAgent({ workspace_id: "ws-other" }));

    expect(await screen.findByText("Shared from another workspace")).toBeInTheDocument();
    expect(
      screen.queryByTestId("publisher-share-usage"),
    ).not.toBeInTheDocument();
    expect(requestJSON).not.toHaveBeenCalled();
    expect(listAgentShares).not.toHaveBeenCalled();
  });

  it("refreshes the publisher summary after revoking the last live share", async () => {
    const user = userEvent.setup();
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const invalidateSpy = vi.spyOn(client, "invalidateQueries");

    listAgentShares
      .mockResolvedValueOnce([
        {
          agent_id: "agent-1",
          workspace_id: "ws-recv",
          created_at: "2026-10-01T08:00:00Z",
        },
      ])
      .mockResolvedValue([]);
    requestJSON
      .mockResolvedValueOnce({ entries: [activeEntry] })
      .mockResolvedValue({ entries: [revokedEntry] });

    mount(makeAgent(), client);

    // The summary starts Active; revoking deletes the live row.
    expect(
      (await screen.findByTestId("publisher-share-usage-row")).textContent,
    ).toContain("Active");

    await user.click(
      screen.getByRole("button", { name: "Stop sharing with ws-recv" }),
    );
    await waitFor(() =>
      expect(deleteAgentShare).toHaveBeenCalledWith("agent-1", "ws-recv"),
    );

    // The summary query is invalidated under the publisher key, and the
    // refetch turns the row into the ended label without a manual reload.
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: sharingKeys.shareUsage("ws-1", "agent-1"),
    });
    await waitFor(() =>
      expect(
        screen.getByTestId("publisher-share-usage-row").textContent,
      ).toContain("Ended"),
    );
  });
});
