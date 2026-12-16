import "../../test/workflow-i18n";
import { beforeEach, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { issueKeys } from "@multica/core/issues/queries";
import { RESOURCES } from "../../locales";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
const getIssue = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", async () => ({
  ...(await vi.importActual("@multica/core/api")),
  api: { getIssue, listIssueStatuses: async () => ({ statuses: [] }) },
}));
vi.mock("@multica/core/paths", async () => ({ ...await vi.importActual("@multica/core/paths"),
  useWorkspacePaths: () => ({
    issueDetail: (id: string) => `/v8/issues/${id}`,
  }),
}));
import { LinkedIssueSummary, type WorkflowIssueBatch } from "./linked-issue-summary";
const issue = {
  id: "child-uuid",
  identifier: "EX-414",
  title: "Implement login",
  status: "in_progress",
};
const navigation: NavigationAdapter = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  pathname: "/v8/chat",
  searchParams: new URLSearchParams(),
  hash: "",
  getShareableUrl: (path) => `https://multica.example${path}`,
  openInNewTab: vi.fn(),
};
function mount(
  props: { issueId?: string; showAction?: boolean; plannedAssignee?: { type: string; id: string }; batch?: WorkflowIssueBatch } = { issueId: "child-uuid" },
  onSelect = vi.fn(),
) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const view = render(
    <I18nProvider locale="en" resources={RESOURCES}>
      <NavigationProvider value={navigation}>
        <QueryClientProvider client={qc}>
          <div onClick={onSelect} onPointerDown={onSelect}>
            <LinkedIssueSummary wsId="ws" {...props} />
          </div>
        </QueryClientProvider>
      </NavigationProvider>
    </I18nProvider>,
  );
  return { ...view, client: qc };
}
beforeEach(() => {
  vi.clearAllMocks();
  getIssue.mockResolvedValue(issue);
});
it("uses batch facts without a per-node issue request", async () => {
  mount({issueId:"child-uuid",batch:{facts:[{...issue,number:14,statusCategory:undefined,assigneeType:null,assigneeId:null}],pending:false,failed:false,retry:vi.fn()}});
  expect(await screen.findByRole("link",{name:/EX-414: Implement login/})).toBeInTheDocument();
  expect(getIssue).not.toHaveBeenCalled();
});
it("keeps batch lookup failures visible without falling back to unbounded per-node queries", async () => {
  const retry=vi.fn();
  mount({issueId:"child-uuid",batch:{facts:[],pending:false,failed:true,retry}});
  expect(screen.getByText("Linked issue is unavailable")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button",{name:"Retry"}));
  expect(retry).toHaveBeenCalledOnce();
  expect(getIssue).not.toHaveBeenCalled();
});
it("resolves a node's linked ID to human-readable identifier and title and opens a desktop tab without selecting/dragging the node", async () => {
  const select = vi.fn();
  mount(undefined, select);
  const link = await screen.findByRole("link", {
    name: /EX-414: Implement login/,
  });
  expect(link).toHaveAttribute(
    "href",
    "https://multica.example/v8/issues/EX-414",
  );
  expect(link).toHaveClass("nodrag", "nopan");
  fireEvent.pointerDown(link);
  fireEvent.click(link);
  expect(select).not.toHaveBeenCalled();
  expect(navigation.openInNewTab).toHaveBeenCalledWith(
    "/v8/issues/EX-414",
    "EX-414: Implement login",
    { activate: true },
  );
  expect(navigation.push).not.toHaveBeenCalled();
  expect(screen.queryByText("child-uuid")).not.toBeInTheDocument();
});
it("shows an explicit pending lookup rather than a UUID or a stale issue title", async () => {
  let resolve!: (value: unknown) => void;
  getIssue.mockReturnValue(
    new Promise((r) => {
      resolve = r;
    }),
  );
  mount();
  expect(screen.getByRole("status")).toHaveTextContent("Loading linked issue");
  expect(screen.queryByRole("link")).not.toBeInTheDocument();
  resolve(issue);
  expect(await screen.findByRole("link")).toHaveTextContent("EX-414");
});
it("keeps an obvious Open issue link available for read-only inspection", async () => {
  mount({ issueId: "child-uuid", showAction: true });
  const link = await screen.findByRole("link", { name: /Open issue: EX-414/ });
  expect(link).toHaveAttribute("target", "_blank");
  expect(await screen.findByText("EX-414")).toBeInTheDocument();
  fireEvent.click(link);
  expect(navigation.openInNewTab).toHaveBeenCalled();
});
it("shows unlinked nodes explicitly without issuing an empty resource lookup", () => {
  mount({});
  expect(screen.getByText("Not dispatched")).toBeInTheDocument();
  expect(getIssue).not.toHaveBeenCalled();
});
it("does not present a broken or unauthorized issue as a navigation target", async () => {
  getIssue.mockRejectedValue(new Error("not found"));
  mount();
  expect(
    await screen.findByText("Linked issue is unavailable"),
  ).toBeInTheDocument();
  expect(screen.queryByRole("link")).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
});

it("shows actual issue status and refreshes it when the existing issue cache is invalidated", async () => {
  const { client } = mount();
  expect(await screen.findByText("In Progress")).toBeInTheDocument();
  getIssue.mockResolvedValue({ ...issue, status: "done" });
  await act(async () => {
    await client.invalidateQueries({
      queryKey: issueKeys.detail("ws", issue.id),
    });
  });
  expect(await screen.findByText("Done")).toBeInTheDocument();
  expect(screen.queryByText("In Progress")).not.toBeInTheDocument();
  expect(screen.getByTitle("Live issue status")).toBeInTheDocument();
});

it("refreshes a remotely completed task when its issue cache is invalidated", async () => {
  const { client } = mount();
  try {
    expect(await screen.findByText("In Progress")).toBeInTheDocument();
    getIssue.mockResolvedValue({ ...issue, title: "Delivered login", status: "done" });
    await act(async () => { await client.invalidateQueries({queryKey:issueKeys.detail("ws",issue.id)}); });
    expect(await screen.findByText("Done")).toBeInTheDocument();
    expect(screen.getByText("Delivered login")).toBeInTheDocument();
    expect(screen.queryByText("In Progress")).not.toBeInTheDocument();
  } finally { client.clear(); }
}, 10000);


it("shows assignment drift only while plan and live issue differ, clearing after refresh", async () => {
  getIssue.mockResolvedValue({ ...issue, assignee_type: "member", assignee_id: "bob" });
  const view = mount({ issueId: "child-uuid", showAction: true, plannedAssignee: { type: "member", id: "alice" } });
  expect(await screen.findByText(/plan assignee differs/)).toBeInTheDocument();
  act(() => view.client.setQueryData(issueKeys.detail("ws", "child-uuid"), { ...issue, assignee_type: "member", assignee_id: "alice" }));
  await waitFor(() => expect(screen.queryByText(/plan assignee differs/)).not.toBeInTheDocument());
});
