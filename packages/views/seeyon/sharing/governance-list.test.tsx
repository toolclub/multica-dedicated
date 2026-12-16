import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { sharingKeys } from "@multica/core/seeyon/sharing";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";

const requestJSON = vi.hoisted(() =>
  vi.fn<(path: string, init?: RequestInit) => Promise<unknown>>(),
);
const toastSuccess = vi.hoisted(() => vi.fn());
const toastError = vi.hoisted(() => vi.fn());
const data = vi.hoisted(() => ({
  role: "owner" as "owner" | "admin" | "member",
  entries: [] as unknown[],
  // The credential-destination block is mounted in the same governance area
  // (sub-requirement 10); an empty audit is its default here.
  usage: { summary: { tasks: 0, members: 0, variables: 0 }, entries: [] as unknown[] },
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
vi.mock("sonner", () => ({
  toast: { success: toastSuccess, error: toastError },
}));

import { GovernanceList } from "./governance-list";

const navigation: NavigationAdapter = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  pathname: "/acme/settings",
  searchParams: new URLSearchParams(),
  hash: "",
  getShareableUrl: (path) => `https://multica.example${path}`,
  openInNewTab: vi.fn(),
};

function mount() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const view = renderWithI18n(
    <NavigationProvider value={navigation}>
      <QueryClientProvider client={client}>
        <GovernanceList wsId="ws-1" />
      </QueryClientProvider>
    </NavigationProvider>,
  );
  return { ...view, client };
}

// Wire fixtures: the contract's fields plus fields the contract never sends.
// Anything outside the governance columns must stay off the screen.
const activeEntry = {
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
    last_failure_at: "2026-10-16T07:59:00Z",
    last_failure_reason: "agent_error.provider_network",
  },
  archived: false,
  sharer_left: false,
  required_variables: ["OPS_TOKEN"],
  configured_variable_users: 5,
  credential_surface: [
    {
      address: "https://ops-platform.example.invalid/api/v1/mcp/",
      injection: "header Authorization",
      names: ["OPS_TOKEN"],
      deployment: false,
      // Not part of the contract: a value must never reach the DOM.
      value: "super-secret-value",
    },
  ],
  // Publisher-only configuration that the receiver must never see.
  custom_env: { OPS_TOKEN: "another-secret-value" },
  instructions: "confidential publisher instructions",
};

const rejectedEntry = {
  ...activeEntry,
  agent_id: "agent-2",
  name: "mika-helper",
  is_builtin: true,
  status: "rejected",
  decided_by: "user-9",
  decided_by_name: "李管理员",
  decided_at: "2026-10-16T08:30:00Z",
  usage: { calls: 0, last_used_at: null, last_failure_reason: null },
  required_variables: ["GITLAB_TOKEN"],
  configured_variable_users: 0,
  credential_surface: [
    {
      address: "https://git.internal.example.invalid/api/v4",
      injection: "env GITLAB_TOKEN",
      names: ["GITLAB_TOKEN"],
      deployment: true,
    },
  ],
};

// A share that references nothing: the list has to say so, not leave the
// fields blank.
const plainEntry = {
  ...activeEntry,
  agent_id: "agent-3",
  name: "docs-writer",
  shared_by_name: null,
  required_variables: [],
  configured_variable_users: null,
  credential_surface: [],
};

function mockApi(
  entries: unknown[] = [activeEntry, rejectedEntry, plainEntry],
  options: { policy?: string; credentialMode?: "off" | "required" } = {},
) {
  let policy = options.policy ?? "allow";
  let credentialMode = options.credentialMode ?? "off";
  requestJSON.mockImplementation((path, init) => {
    if (path.startsWith("/api/sharing/credential-usage")) {
      return Promise.resolve(data.usage);
    }
    if (path === "/api/credential-sharing-policy") {
      if (init?.method === "PUT") {
        credentialMode = (
          JSON.parse(String(init.body)) as { mode: "off" | "required" }
        ).mode;
      }
      return Promise.resolve({ mode: credentialMode });
    }
    if (path === "/api/foreign-agent-policy") {
      if (init?.method === "PUT") {
        const body = JSON.parse(String(init.body)) as { policy: typeof policy };
        policy = body.policy;
        return Promise.resolve({
          policy,
          applied: true,
          affected_agents: [],
          affected_automations: [],
        });
      }
      return Promise.resolve({ policy });
    }
    if (init?.method === "DELETE") return Promise.resolve(undefined);
    if (init?.method === "PATCH") {
      const body = JSON.parse(String(init.body)) as { status: string };
      return Promise.resolve({
        agent_id: path.split("/")[3],
        workspace_id: "ws-1",
        status: body.status,
        decided_by: "user-1",
        decided_at: "2026-10-16T09:00:00Z",
      });
    }
    return Promise.resolve(entries);
  });
}

beforeEach(() => {
  vi.clearAllMocks();
  data.role = "owner";
  data.entries = [activeEntry, rejectedEntry, plainEntry];
  data.usage = { summary: { tasks: 0, members: 0, variables: 0 }, entries: [] };
  mockApi();
});

describe("GovernanceList", () => {
  it("renders every governance column and no publisher configuration", async () => {
    mount();

    const rows = await screen.findAllByTestId("governance-row");
    expect(rows).toHaveLength(3);
    const active = rows[0]!;

    expect(active).toHaveTextContent("ops-platform");
    expect(active).toHaveTextContent("zhongduanceshibu");
    expect(active).toHaveTextContent("张文俊");
    expect(active).toHaveTextContent("Active");
    expect(active).toHaveTextContent("59");
    expect(active).toHaveTextContent("Network error reaching provider");
    expect(active).toHaveTextContent("OPS_TOKEN");
    expect(active).toHaveTextContent("5 members have configured it");

    const surface = within(active).getByTestId("credential-surface");
    expect(surface).toHaveTextContent(
      "https://ops-platform.example.invalid/api/v1/mcp/",
    );
    expect(surface).toHaveTextContent("header Authorization");
    expect(surface).toHaveTextContent("OPS_TOKEN");

    // FR13: the wire never carries values, and this client never renders any.
    expect(document.body.textContent).not.toContain("super-secret-value");
    expect(document.body.textContent).not.toContain("another-secret-value");
    expect(document.body.textContent).not.toContain(
      "confidential publisher instructions",
    );
    expect(document.body.textContent).not.toContain("custom_env");
  });

  it("shows the decision trace, the built-in mark and the deployment mark", async () => {
    mount();

    const rows = await screen.findAllByTestId("governance-row");
    const rejected = rows[1]!;
    expect(rejected).toHaveTextContent("Rejected here");
    expect(rejected).toHaveTextContent("Rejected by 李管理员");
    expect(rejected).toHaveTextContent("Built-in");
    const surface = within(rejected).getByTestId("credential-surface");
    expect(surface).toHaveTextContent("env GITLAB_TOKEN");
    expect(surface).toHaveTextContent("Deployment");
    // Zero configured members is stated, not implied by a missing badge.
    expect(rejected).toHaveTextContent("No member has configured it");

    const plain = rows[2]!;
    expect(plain).toHaveTextContent("Unknown member");
    expect(plain).toHaveTextContent("No decision yet");
    expect(plain).toHaveTextContent("No variables referenced");
  });

  it("shows when the last failure happened (FR9 reason freshness)", async () => {
    requestJSON.mockImplementation((path: string) =>
      Promise.resolve(
        path.endsWith("/foreign")
          ? [activeEntry]
          : path === "/api/credential-sharing-policy"
            ? { mode: "off" }
            : { policy: "allow" },
      ),
    );
    mount();

    await waitFor(() => expect(screen.getByTestId("governance-row")).toBeInTheDocument());
    expect(screen.getByTestId("governance-last-failure-at")).toBeInTheDocument();
  });

  it("marks a share whose sharer left, without changing its status (LC-1/LC-3)", async () => {
    requestJSON.mockImplementation((path: string) =>
      Promise.resolve(
        path.endsWith("/foreign")
          ? [{ ...activeEntry, sharer_left: true }]
          : path === "/api/credential-sharing-policy"
            ? { mode: "off" }
            : { policy: "allow" },
      ),
    );
    mount();

    await waitFor(() => expect(screen.getByTestId("governance-row")).toBeInTheDocument());
    expect(screen.getByTestId("sharer-left")).toBeInTheDocument();
    // 分享人离开不改变状态：徽标仍是「生效」。
    expect(screen.getByTestId("governance-status")).toHaveTextContent("Active");
  });

  it("marks a share whose agent was archived by the publisher", async () => {
    requestJSON.mockImplementation((path: string) =>
      Promise.resolve(
        path.endsWith("/foreign")
          ? [{ ...activeEntry, archived: true }]
          : path === "/api/credential-sharing-policy"
            ? { mode: "off" }
            : { policy: "allow" },
      ),
    );
    mount();

    await waitFor(() => expect(screen.getByTestId("governance-row")).toBeInTheDocument());
    expect(screen.getByTestId("governance-archived")).toBeInTheDocument();
  });

  it("offers the four governance actions and applies a rejection", async () => {
    const user = userEvent.setup();
    mount();

    const rows = await screen.findAllByTestId("governance-row");
    const active = rows[0]!;
    const rejected = rows[1]!;
    // Reject on an active share, lift on a rejected one, remove either way,
    // plus the workspace policy switch at the top of the list.
    expect(
      within(active).getByTestId("share-decision-reject"),
    ).toBeInTheDocument();
    expect(
      within(active).queryByTestId("share-decision-lift"),
    ).not.toBeInTheDocument();
    expect(
      within(rejected).getByTestId("share-decision-lift"),
    ).toBeInTheDocument();
    expect(
      within(rejected).queryByTestId("share-decision-reject"),
    ).not.toBeInTheDocument();
    expect(
      within(active).getByTestId("share-decision-remove"),
    ).toBeInTheDocument();
    expect(
      screen.getByTestId("foreign-agent-policy-switch"),
    ).toBeInTheDocument();
    // US-3: the credential-confirmation switch is the second section of the
    // same owner/admin-only governance block.
    expect(
      screen.getByTestId("credential-sharing-policy-switch"),
    ).toBeInTheDocument();

    await user.click(within(active).getByTestId("share-decision-reject"));
    await waitFor(() => {
      const patch = requestJSON.mock.calls.find(
        ([, init]) => init?.method === "PATCH",
      );
      expect(patch?.[0]).toBe("/api/agents/agent-1/shares/ws-1");
      expect(JSON.parse(String(patch?.[1]?.body))).toEqual({
        status: "rejected",
      });
    });
    expect(toastSuccess).toHaveBeenCalledWith("Share rejected");

    // Lifting goes back through the same endpoint with the other status.
    await user.click(within(rejected).getByTestId("share-decision-lift"));
    await waitFor(() =>
      expect(
        requestJSON.mock.calls.filter(([, init]) => init?.method === "PATCH"),
      ).toHaveLength(2),
    );
    const patches = requestJSON.mock.calls.filter(
      ([, init]) => init?.method === "PATCH",
    );
    expect(patches[1]?.[0]).toBe("/api/agents/agent-2/shares/ws-1");
    expect(JSON.parse(String(patches[1]?.[1]?.body))).toEqual({
      status: "active",
    });
  });

  it("confirms removal before deleting the share", async () => {
    const user = userEvent.setup();
    mount();

    const rows = await screen.findAllByTestId("governance-row");
    await user.click(
      within(rows[0]!).getByTestId("share-decision-remove"),
    );
    // Nothing is deleted until the consequence is confirmed.
    expect(
      requestJSON.mock.calls.filter(([, init]) => init?.method === "DELETE"),
    ).toHaveLength(0);
    expect(
      screen.getByText(/stops being available here/),
    ).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Remove" }));
    await waitFor(() => {
      const del = requestJSON.mock.calls.find(
        ([, init]) => init?.method === "DELETE",
      );
      expect(del?.[0]).toBe("/api/agents/agent-1/shares/ws-1");
    });
    expect(toastSuccess).toHaveBeenCalledWith("Share removed");
  });

  it("shows a member their own credential audit but no governance roster", async () => {
    data.role = "member";
    data.usage = {
      summary: { tasks: 1, members: 1, variables: 1 },
      entries: [
        {
          used_at: "2026-10-17T01:58:39Z",
          user_id: "user-1",
          user_name: "张文俊",
          agent_id: "agent-1",
          agent_name: "ops-platform",
          publisher_workspace_id: "ws-pub",
          publisher_workspace_name: "zhongduanceshibu",
          variables: ["GITLAB_TOKEN"],
        },
      ],
    };
    mount();

    expect(await screen.findByTestId("governance-no-access")).toHaveTextContent(
      "Only workspace owners and admins can govern foreign agents.",
    );
    expect(screen.queryByTestId("governance-row")).not.toBeInTheDocument();
    expect(screen.queryByTestId("credential-surface")).not.toBeInTheDocument();
    expect(screen.queryByTestId("foreign-agent-policy-switch")).not.toBeInTheDocument();
    expect(
      screen.queryByTestId("credential-sharing-policy-switch"),
    ).not.toBeInTheDocument();
    // The audit is member-readable and server-scoped, so it IS requested and
    // rendered (sub-requirement 10); the governance roster is not.
    expect(requestJSON).toHaveBeenCalledTimes(1);
    expect(requestJSON.mock.calls[0]?.[0]).toBe(
      "/api/sharing/credential-usage",
    );
    expect(screen.getByTestId("credential-usage")).toHaveTextContent(
      "Your runs that sent personal variables",
    );
    expect(await screen.findByTestId("credential-usage-row")).toHaveTextContent(
      "张文俊",
    );
  });

  it("states an empty roster and the workspace's blocked policy", async () => {
    mockApi([], { policy: "deny" });
    mount();

    expect(
      await screen.findByText("No foreign agents in this workspace"),
    ).toBeInTheDocument();
    expect(await screen.findByText(/blocked in this workspace/)).toBeInTheDocument();
    expect(screen.queryByTestId("governance-row")).not.toBeInTheDocument();
  });

  it("reports a failed roster load instead of an empty list", async () => {
    requestJSON.mockImplementation((path, init) => {
      if (path === "/api/foreign-agent-policy") {
        return Promise.resolve({ policy: "allow" });
      }
      if (path === "/api/credential-sharing-policy") {
        return Promise.resolve({ mode: "off" });
      }
      if (path.startsWith("/api/sharing/credential-usage")) {
        return Promise.resolve(data.usage);
      }
      if (init?.method) return Promise.resolve(undefined);
      return Promise.reject(new Error("offline"));
    });
    mount();

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Couldn't load foreign agents",
    );
  });

  it("invalidates the publisher summary when a rejection changes its status", async () => {
    const user = userEvent.setup();
    data.entries = [activeEntry];
    mockApi([activeEntry]);

    const { client } = mount();
    const invalidateSpy = vi.spyOn(client, "invalidateQueries");

    await user.click(await screen.findByTestId("share-decision-reject"));

    // The publisher's summary row must flip to Rejected without waiting out
    // its 30s staleTime: the receiver's decision invalidates the summary key
    // under the publisher workspace.
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: sharingKeys.shareUsage("ws-src", "agent-1"),
    });
  });
});
