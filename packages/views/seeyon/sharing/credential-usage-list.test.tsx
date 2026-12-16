import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderWithI18n } from "../../test/i18n";

// Only the API boundary is faked: the schema, the query and the component run
// their real code paths against a real QueryClient.
const requestJSON = vi.hoisted(() =>
  vi.fn<(path: string, init?: RequestInit) => Promise<unknown>>(),
);
const data = vi.hoisted(() => ({
  role: "owner" as "owner" | "admin" | "member",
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

import { CredentialUsageList } from "./credential-usage-list";

// Wire fixture: the contract fields plus fields the contract never sends. A
// value or task id must never reach the DOM (spec CU-3 / AC1).
const usage = {
  summary: { tasks: 2, members: 2, variables: 2 },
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
      value: "super-secret-value",
      task_id: "task-internal-id",
    },
    {
      used_at: "2026-10-16T08:00:00Z",
      user_id: "user-2",
      user_name: null,
      agent_id: "agent-2",
      agent_name: "mika-helper",
      publisher_workspace_id: "ws-pub-2",
      publisher_workspace_name: "other-workspace",
      variables: ["OPS_TOKEN"],
    },
  ],
};

function mount(locale: "en" | "zh-Hans" = "en") {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return renderWithI18n(
    <QueryClientProvider client={client}>
      <CredentialUsageList wsId="ws-1" />
    </QueryClientProvider>,
    { locale },
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  data.role = "owner";
  requestJSON.mockResolvedValue(usage);
});

describe("CredentialUsageList", () => {
  it("renders the five audit columns for an owner and no values", async () => {
    mount();

    const rows = await screen.findAllByTestId("credential-usage-row");
    expect(rows).toHaveLength(2);
    expect(requestJSON).toHaveBeenCalledTimes(1);
    expect(requestJSON.mock.calls[0]?.[0]).toBe(
      "/api/sharing/credential-usage",
    );

    // Role scope is stated, because a shorter list does not explain itself.
    expect(screen.getByTestId("credential-usage-scope")).toHaveTextContent(
      "Runs where a member sent personal variables to another workspace's agent.",
    );
    // The window aggregate agrees with the rows.
    expect(screen.getByTestId("credential-usage")).toHaveTextContent(
      "2 runs · 2 members · 2 variables",
    );

    for (const header of [
      "Time",
      "Member",
      "Agent",
      "Target workspace",
      "Variables",
    ]) {
      expect(
        within(screen.getByTestId("credential-usage")).getByRole(
          "columnheader",
          { name: header },
        ),
      ).toBeInTheDocument();
    }

    const first = rows[0]!;
    expect(first).toHaveTextContent("张文俊");
    expect(first).toHaveTextContent("ops-platform");
    expect(first).toHaveTextContent("zhongduanceshibu");
    expect(first).toHaveTextContent("GITLAB_TOKEN, OPS_TOKEN");
    // The raw ISO travels on the <time> element so the audit row can be
    // copied or asserted even when the locale rendering differs.
    expect(first.querySelector("time")).toHaveAttribute(
      "datetime",
      "2026-10-17T01:58:39Z",
    );

    // A deleted account still has a row: the member name falls back.
    expect(rows[1]).toHaveTextContent("Unknown member");
    expect(rows[1]).toHaveTextContent("mika-helper");

    // Never a value, never the publisher's task id.
    expect(document.body.textContent).not.toContain("super-secret-value");
    expect(document.body.textContent).not.toContain("task-internal-id");
  });

  it("tells a member the rows are their own", async () => {
    data.role = "member";
    mount();

    expect(
      await screen.findByTestId("credential-usage-scope"),
    ).toHaveTextContent(
      "Your runs that sent personal variables to another workspace's agent.",
    );
    // The component must not drop rows client-side: the server already scoped
    // them and this fixture represents one member's rows.
    expect(await screen.findAllByTestId("credential-usage-row")).toHaveLength(2);
  });

  it("renders localized column labels", async () => {
    mount("zh-Hans");

    expect(
      await screen.findByRole("columnheader", { name: "时间" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "目标工作区" }),
    ).toBeInTheDocument();
    expect(
      screen.getByTestId("credential-usage-scope"),
    ).toHaveTextContent("本区成员把个人变量发往其它工作区智能体的运行记录。");
  });

  it("states the empty audit instead of rendering an empty table", async () => {
    requestJSON.mockResolvedValue({
      summary: { tasks: 0, members: 0, variables: 0 },
      entries: [],
    });
    mount();

    expect(
      await screen.findByTestId("credential-usage-empty"),
    ).toHaveTextContent(
      "No personal variable has been sent to another workspace's agent yet",
    );
    expect(
      screen.queryByTestId("credential-usage-row"),
    ).not.toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
  });

  it("shows a readable error when the audit cannot be loaded", async () => {
    requestJSON.mockRejectedValue(new Error("offline"));
    mount();

    expect(
      await screen.findByTestId("credential-usage-error"),
    ).toHaveTextContent("Couldn't load credential destinations");
    // A failed read must not masquerade as "nothing was sent".
    expect(
      screen.queryByTestId("credential-usage-empty"),
    ).not.toBeInTheDocument();
  });

  it("treats a malformed body as an error, not as an empty audit", async () => {
    requestJSON.mockResolvedValue({ entries: "not-an-array" });
    mount();

    expect(
      await screen.findByTestId("credential-usage-error"),
    ).toHaveTextContent("Couldn't load credential destinations");
    expect(
      screen.queryByTestId("credential-usage-empty"),
    ).not.toBeInTheDocument();
  });
});
