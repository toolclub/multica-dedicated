import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { Agent } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";

// Only the API boundary is faked. The visibility gate, the query and the
// rendering all run their real code paths.
const requestJSON = vi.hoisted(() =>
  vi.fn<(path: string, init?: RequestInit) => Promise<unknown>>(),
);
const data = vi.hoisted(() => ({
  role: "owner" as "owner" | "admin" | "member",
  userId: "user-owner",
}));

vi.mock("@multica/core/api", async () => {
  const actual =
    await vi.importActual<typeof import("@multica/core/api")>(
      "@multica/core/api",
    );
  return { ...actual, api: { requestJSON } };
});
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ role: data.role, isLoading: false }),
}));
vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));
// Zustand stores are mocked with their callable shape, per the repo's testing
// rules: the component calls `useAuthStore(selector)`.
vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "user-owner" } };
  const useAuthStore = (selector?: (s: typeof state) => unknown) =>
    selector ? selector(state) : state;
  useAuthStore.getState = () => state;
  return { useAuthStore };
});

import { PublisherShareUsage } from "./publisher-share-usage";

const navigation: NavigationAdapter = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  pathname: "/acme/agents/agent-1",
  searchParams: new URLSearchParams(),
  hash: "",
  getShareableUrl: (path) => `https://multica.example${path}`,
  openInNewTab: vi.fn(),
};

function makeAgent(overrides: Partial<Agent> = {}): Agent {
  return {
    id: "agent-1",
    workspace_id: "ws-1",
    name: "ops-platform",
    owner_id: "user-owner",
    ...overrides,
  } as Agent;
}

function mount(agent: Agent, hasLiveShares = true) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return renderWithI18n(
    <NavigationProvider value={navigation}>
      <QueryClientProvider client={client}>
        <PublisherShareUsage agent={agent} hasLiveShares={hasLiveShares} />
      </QueryClientProvider>
    </NavigationProvider>,
  );
}

const entries = [
  {
    workspace_id: "ws-recv",
    workspace_name: "comi-app",
    status: "active",
    calls: 3,
    last_used_at: "2026-10-16T07:58:00Z",
    last_failure_reason: "agent_error.provider_network",
    // Cost attribution (③): what this target workspace consumed and what it
    // cost the publisher. 1_500 tokens → "1.5K"; 2.5e9 ticks → $0.25.
    input_tokens: 1_000,
    output_tokens: 300,
    cache_read_tokens: 150,
    cache_write_tokens: 50,
    cost_usd_ticks: 2_500_000_000,
    uncosted_input_tokens: 0,
    uncosted_output_tokens: 0,
    uncosted_cache_read_tokens: 0,
    uncosted_cache_write_tokens: 0,
  },
  {
    workspace_id: "ws-rejected",
    workspace_name: "zhongduanceshibu",
    status: "rejected",
    calls: 0,
    last_used_at: null,
    last_failure_reason: null,
  },
];

beforeEach(() => {
  requestJSON.mockReset();
  data.role = "owner";
  data.userId = "user-owner";
});

describe("PublisherShareUsage", () => {
  it("lists every target workspace with status, runs, last use and failure", async () => {
    requestJSON.mockResolvedValue({ entries });
    mount(makeAgent());

    await waitFor(() =>
      expect(screen.getAllByTestId("publisher-share-usage-row")).toHaveLength(2),
    );
    const rows = screen.getAllByTestId("publisher-share-usage-row");
    expect(rows[0]?.textContent).toContain("comi-app");
    expect(rows[0]?.textContent).toContain("3");
    // A rejected share still appears: the publisher has to see it was refused.
    expect(rows[1]?.textContent).toContain("zhongduanceshibu");
    // No receiving-side content may appear — the contract sends none.
    expect(rows[0]?.textContent).not.toContain("issue");
  });

  it("shows the tokens and the cost each target workspace caused", async () => {
    requestJSON.mockResolvedValue({ entries });
    mount(makeAgent());

    await waitFor(() =>
      expect(screen.getAllByTestId("publisher-share-usage-row")).toHaveLength(2),
    );
    const rows = screen.getAllByTestId("publisher-share-usage-row");
    expect(rows[0]?.textContent).toContain("1.5K");
    expect(rows[0]?.textContent).toContain("$0.25");
    // The rejected share never ran anything: no token line, no money.
    expect(screen.queryAllByTestId("publisher-share-usage-tokens")).toHaveLength(1);
    expect(screen.queryAllByTestId("publisher-share-usage-cost")).toHaveLength(1);
    expect(rows[1]?.textContent).not.toContain("$");
  });

  it("marks an amount that leaves unpriced usage out", async () => {
    requestJSON.mockResolvedValue({
      entries: [{ ...entries[0], uncosted_input_tokens: 400 }],
    });
    mount(makeAgent());

    await waitFor(() =>
      expect(screen.getByTestId("publisher-share-usage-cost")).toBeInTheDocument(),
    );
    expect(screen.getByTestId("publisher-share-usage-cost").textContent).toContain(
      "partly unpriced",
    );
  });

  it("shows unpriced tokens instead of $0.00 when no amount was reported", async () => {
    requestJSON.mockResolvedValue({
      entries: [
        {
          ...entries[0],
          cost_usd_ticks: 0,
          uncosted_input_tokens: 20_080,
          uncosted_output_tokens: 0,
          uncosted_cache_read_tokens: 0,
          uncosted_cache_write_tokens: 0,
        },
      ],
    });
    mount(makeAgent());

    await waitFor(() =>
      expect(screen.getByTestId("publisher-share-usage-cost")).toBeInTheDocument(),
    );
    const slot = screen.getByTestId("publisher-share-usage-cost");
    // No invented estimate and no misleading zero: the slot carries the
    // unpriced token count instead (COST-6 Delta).
    expect(slot.textContent).toContain("unpriced");
    expect(slot.textContent).not.toContain("$");
    expect(slot.textContent).not.toContain("partly unpriced");
  });

  it("shows a real zero when the rows were priced at no cost", async () => {
    requestJSON.mockResolvedValue({
      entries: [
        {
          ...entries[0],
          cost_usd_ticks: 0,
          uncosted_input_tokens: 0,
          uncosted_output_tokens: 0,
          uncosted_cache_read_tokens: 0,
          uncosted_cache_write_tokens: 0,
        },
      ],
    });
    mount(makeAgent());

    await waitFor(() =>
      expect(screen.getByTestId("publisher-share-usage-cost")).toBeInTheDocument(),
    );
    expect(screen.getByTestId("publisher-share-usage-cost").textContent).toContain(
      "$0.00",
    );
  });

  it("does not round a sub-cent amount down to $0.00", async () => {
    requestJSON.mockResolvedValue({
      entries: [{ ...entries[0], cost_usd_ticks: 1_000_000 }],
    });
    mount(makeAgent());

    await waitFor(() =>
      expect(screen.getByTestId("publisher-share-usage-cost")).toBeInTheDocument(),
    );
    expect(screen.getByTestId("publisher-share-usage-cost").textContent).toContain(
      "<$0.01",
    );
  });

  it("labels a target whose share row is gone and keeps its history", async () => {
    requestJSON.mockResolvedValue({
      entries: [{ ...entries[0], status: "revoked" }],
    });
    mount(makeAgent());

    await waitFor(() =>
      expect(screen.getAllByTestId("publisher-share-usage-row")).toHaveLength(1),
    );
    const row = screen.getByTestId("publisher-share-usage-row");
    expect(row.textContent).toContain("Ended");
    // The history stays visible after the share row is gone (COST-10).
    expect(row.textContent).toContain("3");
    expect(row.textContent).toContain("1.5K");
    expect(row.textContent).toContain("$0.25");
  });

  it("shows the tokens but no amount to a plain member who only owns the agent", async () => {
    data.role = "member";
    // The server filters the money fields out for this caller (design A4), so
    // the fixture carries no amount at all.
    requestJSON.mockResolvedValue({
      entries: [
        {
          ...entries[0],
          cost_usd_ticks: undefined,
          uncosted_input_tokens: undefined,
          uncosted_output_tokens: undefined,
          uncosted_cache_read_tokens: undefined,
          uncosted_cache_write_tokens: undefined,
        },
      ],
    });
    mount(makeAgent({ owner_id: "user-owner" }));

    await waitFor(() =>
      expect(screen.getAllByTestId("publisher-share-usage-row")).toHaveLength(1),
    );
    const row = screen.getByTestId("publisher-share-usage-row");
    expect(row.textContent).toContain("1.5K");
    expect(row.textContent).not.toContain("$");
    expect(screen.queryByTestId("publisher-share-usage-cost")).not.toBeInTheDocument();
  });

  it("keeps the ended history visible when the last live share is gone", async () => {
    requestJSON.mockResolvedValue({
      entries: [{ ...entries[0], status: "revoked" }],
    });
    mount(makeAgent(), false);

    await waitFor(() =>
      expect(screen.getByTestId("publisher-share-usage")).toBeInTheDocument(),
    );
    expect(screen.getByTestId("publisher-share-usage-row").textContent).toContain(
      "Ended",
    );
  });

  it("renders nothing when there is neither a live share nor history", async () => {
    requestJSON.mockResolvedValue({ entries: [] });
    mount(makeAgent(), false);

    await waitFor(() => expect(requestJSON).toHaveBeenCalledTimes(1));
    expect(screen.queryByTestId("publisher-share-usage")).not.toBeInTheDocument();
  });

  it("asks the contract endpoint only for this agent", async () => {
    requestJSON.mockResolvedValue({ entries: [] });
    mount(makeAgent());

    await waitFor(() => expect(requestJSON).toHaveBeenCalledTimes(1));
    expect(requestJSON.mock.calls[0]?.[0]).toBe("/api/agents/agent-1/share-usage");
  });

  it("stays out of the way for a plain member who owns nothing here", async () => {
    data.role = "member";
    requestJSON.mockResolvedValue({ entries });
    mount(makeAgent({ owner_id: "someone-else" }));

    expect(screen.queryByTestId("publisher-share-usage")).not.toBeInTheDocument();
    // Not just hidden: the request is never made.
    expect(requestJSON).not.toHaveBeenCalled();
  });

  it("shows the block to the agent owner even without an admin role", async () => {
    data.role = "member";
    requestJSON.mockResolvedValue({ entries: [] });
    mount(makeAgent({ owner_id: "user-owner" }));

    await waitFor(() =>
      expect(screen.getByTestId("publisher-share-usage")).toBeInTheDocument(),
    );
  });

  it("keeps the block but says nothing was shared when the list is empty", async () => {
    requestJSON.mockResolvedValue({ entries: [] });
    mount(makeAgent());

    await waitFor(() =>
      expect(screen.getByTestId("publisher-share-usage")).toBeInTheDocument(),
    );
    expect(screen.queryByTestId("publisher-share-usage-row")).not.toBeInTheDocument();
  });
});
