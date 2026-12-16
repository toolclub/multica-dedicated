import "../../test/workflow-i18n";
import { beforeEach, expect, it, vi } from "vitest";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { workflowKeys, workflowReferencesOptions } from "@multica/core/seeyon/workflows";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
const requests = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", async () => ({
  ...(await vi.importActual("@multica/core/api")),
  api: { requestJSON: requests },
}));
vi.mock("@multica/core/paths", async () => ({ ...await vi.importActual("@multica/core/paths"),
  useWorkspacePaths: () => ({
    issueDetail: (id: string) => `/v8/issues/${id}`,
  }),
}));
vi.mock("./workflow-canvas", () => ({
  WorkflowCanvas: ({
    graph,
    readOnly,
    highlightIssueId,
    nodeActionIssueId,
    executionReadOnly,
  }: {
    graph: { nodes: { title: string }[] };
    readOnly: boolean;
    highlightIssueId?: string;
    nodeActionIssueId?: string;
    executionReadOnly?: boolean;
  }) => (
    <div
      data-testid="parent-canvas"
      data-read-only={String(readOnly)}
      data-highlight-issue={highlightIssueId}
      data-acceptance-issue={nodeActionIssueId}
      data-execution-read-only={String(executionReadOnly)}
    >
      {graph.nodes.map((node, index) => (
        <span key={index}>{node.title}</span>
      ))}
    </div>
  ),
}));
import { ChildIssueWorkflowReference } from "./child-issue-workflow-reference";
const graph = (title: string) => ({
  nodes: [
    {
      id: "review",
      title,
      description: "Check the result",
      assignee: { type: "member", id: "alice" },
      position: { x: 0, y: 0 },
      issue_id: "child",
    },
  ],
  edges: [],
});
const reference = {
  id: "parent-reference",
  workspace_id: "ws",
  issue_id: "parent",
  kind: "reference",
  name: "Unpublished rename",
  active_name: "Release plan",
  version: 4,
  active_revision: 3,
  graph: graph("Unpublished draft node"),
  active_graph: graph("Applied review"),
  created_at: "now",
  updated_at: "now",
};
const navigation: NavigationAdapter = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  pathname: "/v8/issues/child",
  searchParams: new URLSearchParams(),
  hash: "",
  getShareableUrl: (path) => path,
  openInNewTab: vi.fn(),
};
function mount() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const view = render(
    <NavigationProvider value={navigation}>
      <QueryClientProvider client={client}>
        <ChildIssueWorkflowReference
          wsId="ws"
          issueId="child"
          parentIssueId="parent"
        />
      </QueryClientProvider>
    </NavigationProvider>,
  );
  return { ...view, client };
}
function mockReferences(value:unknown) {
  requests.mockImplementation(async (path:string) => {
    if (path.endsWith("/config")) return { enabled:false };
    if (path.endsWith("/execution")) return {state:"active",version:1,plan_hash:"plan",nodes:[]};
    return value;
  });
}
beforeEach(() => {
  vi.clearAllMocks();
  mockReferences([reference]);
});
it("opens the parent's applied reference read-only, highlights this child, and links to the parent", async () => {
  mount();
  fireEvent.click(
    await screen.findByRole("button", { name: "View parent workflow" }),
  );
  expect(screen.getByTestId("parent-canvas")).toHaveTextContent(
    "Applied review",
  );
  expect(screen.getByTestId("parent-canvas")).toHaveAttribute(
    "data-read-only",
    "true",
  );
  expect(screen.getByTestId("parent-canvas")).toHaveAttribute(
    "data-highlight-issue",
    "child",
  );
  expect(screen.getByTestId("parent-canvas")).toHaveAttribute(
    "data-acceptance-issue",
    "child",
  );
  expect(screen.getByTestId("parent-canvas")).toHaveAttribute(
    "data-execution-read-only",
    "true",
  );
  expect(screen.queryByText("Unpublished draft node")).not.toBeInTheDocument();
  expect(screen.getByLabelText("Workflow name")).toHaveValue("Release plan");
  expect(
    screen.queryByRole("button", { name: "Save and attach" }),
  ).not.toBeInTheDocument();
  expect(
    screen.queryByRole("button", { name: "Save draft" }),
  ).not.toBeInTheDocument();
  expect(requests.mock.calls.find(([path]) => String(path).includes("/references?"))?.[0]).toContain("issue_id=parent");
  fireEvent.click(screen.getByRole("link", { name: "Open parent issue" }));
  expect(navigation.openInNewTab).toHaveBeenCalledWith(
    "/v8/issues/parent",
    undefined,
    { activate: true },
  );
});
it("shows no workflow creation button when the parent has no reference", async () => {
  mockReferences([]);
  const { container } = mount();
  await waitFor(() => expect(requests).toHaveBeenCalled());
  expect(container).toBeEmptyDOMElement();
});
it("shows only this child's unmet workflow prerequisites before opening the canvas", async () => {
  const node = { node_id: "review", round: 4, issue_id: "child", state: "waiting", reason: "workflow_waiting_for_predecessor" };
  let state = node.state;
  requests.mockImplementation(async (path: string) => {
    if (path.endsWith("/execution")) return {
      state: "active", version: 13, plan_hash: "hash", nodes: [
        { ...node, state }, { ...node, node_id: "another-node", issue_id: "other-child" },
      ],
    };
    return [reference];
  });
  const { client } = mount();
  expect(await screen.findByText("Waiting for prerequisites")).toBeInTheDocument();
  state = "running";
  await act(async () => { await client.invalidateQueries({ queryKey: workflowKeys.execution("ws", reference.id) }); });
  await waitFor(() => expect(screen.queryByText("Waiting for prerequisites")).not.toBeInTheDocument());
});
it("does not expose the parent's unapplied draft as a child workflow", async () => {
  mockReferences([
    { ...reference, active_revision: null, active_graph: null },
  ]);
  const { container } = mount();
  await waitFor(() => expect(requests).toHaveBeenCalled());
  expect(container).toBeEmptyDOMElement();
});
it("follows a new applied parent version while the child remains read-only", async () => {
  const { client } = mount();
  fireEvent.click(
    await screen.findByRole("button", { name: "View parent workflow" }),
  );
  mockReferences([
    {
      ...reference,
      version: 6,
      active_revision: 5,
      active_graph: graph("New applied review"),
    },
  ]);
  await act(async () => {
    await client.invalidateQueries({
      queryKey: workflowReferencesOptions("ws", { issueId: "parent" }, true).queryKey,
    });
  });
  expect(await screen.findByText("New applied review")).toBeInTheDocument();
  expect(screen.getByTestId("parent-canvas")).toHaveAttribute(
    "data-read-only",
    "true",
  );
});
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (selector: (state: unknown) => unknown) => selector({ user: { id: "alice" } }),
    { getState: () => ({ user: { id: "alice" } }) },
  ),
}));

it("finds an ancestor coordinator through nested squad tasks and opens that coordinator", async () => {
  mockReferences([{ ...reference, issue_id: "root-coordinator" }]);
  mount();
  fireEvent.click(await screen.findByRole("button", { name: "View parent workflow" }));
  expect(requests.mock.calls.find(([path]) => String(path).includes("/references?"))?.[0]).toContain("inherit=true");
  fireEvent.click(screen.getByRole("link", { name: "Open parent issue" }));
  expect(navigation.openInNewTab).toHaveBeenCalledWith("/v8/issues/root-coordinator", undefined, { activate: true });
});
it("refreshes nodes and automatic issue links on workspace workflow invalidation", async () => {
  const { client } = mount();
  try {
    fireEvent.click(await screen.findByRole("button", { name: "View parent workflow" }));
    mockReferences([{ ...reference, version: 8, active_revision: 8, active_graph: {
      nodes: [...graph("Applied review").nodes, { ...graph("New squad stage").nodes[0], id: "squad-stage", issue_id: "new-child" }], edges: [],
    } }]);
    await act(async () => { await client.invalidateQueries({queryKey:["workspaces","ws","seeyon-workflows"]}); });
    await waitFor(() => expect(screen.getByTestId("parent-canvas")).toHaveTextContent("New squad stage"));
    expect(screen.getByTestId("parent-canvas")).toHaveAttribute("data-read-only", "true");
  } finally { client.clear(); }
}, 10000);

it("warns and offers retry when refreshing a previously loaded plan fails", async () => {
  const { client } = mount();
  expect(await screen.findByRole("button", { name: "View parent workflow" })).toBeInTheDocument();
  requests.mockRejectedValue(new Error("offline"));
  await act(async () => { await client.invalidateQueries({ queryKey: workflowReferencesOptions("ws", { issueId: "parent" }, true).queryKey }); });
  expect(await screen.findByRole("alert")).toHaveTextContent("may be out of date");
  expect(screen.getByRole("button", { name: "View parent workflow" })).toBeInTheDocument();
  mockReferences([reference]);
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
});

vi.mock("../../projects/components/project-picker", () => ({
  ProjectPicker: ({ projectId, disabled, onUpdate }: { projectId: string | null; disabled: boolean; onUpdate: (update: {project_id: string}) => void }) =>
    <select aria-label="Workflow project" value={projectId ?? ""} disabled={disabled} onChange={(event) => onUpdate({project_id: event.target.value})}>
      <option value="">No project</option><option value="project">Delivery project</option>
    </select>,
}));

it("reloads the parent when the execution has a new downstream step before showing rework choices", async () => {
  const latest = {
    nodes: [...reference.active_graph.nodes, {...graph("Testing").nodes[0],id:"test",issue_id:"other"}],
    edges: [{id:"next",source:"review",target:"test",kind:"dependency"}],
  };
  let reads = 0;
  requests.mockImplementation(async (path:string) => {
    if(path.endsWith("/execution")) return {state:"active",version:13,plan_hash:"new",nodes:[
      {node_id:"review",round:2,issue_id:"child",state:"accepted",allowed_actions:["rework"]},
      {node_id:"test",round:1,issue_id:"other",state:"running"},
    ]};
    if(path.endsWith("/config"))return {enabled:true,supports_node_only_rework:true};
    return [++reads === 1 ? {...reference,active_plan_hash:"old"} :
      {...reference,active_plan_hash:"new",active_graph:latest}];
  });
  const view=mount();
  try {
    fireEvent.click(await screen.findByRole("button",{name:"Request rework"}));
    expect(await screen.findByRole("radio",{name:"Redo this step only"})).toBeVisible();
    expect(screen.getByTestId("workflow-rework-scope")).toHaveTextContent("Testing");
    expect(reads).toBe(2);
  } finally {view.unmount();view.client.clear();}
});

it("preserves node-only scope and rework text when inspecting and closing the parent diagram", async () => {
  const activeGraph = {
    nodes: [...reference.active_graph.nodes, {...graph("Deploy").nodes[0],id:"deploy",issue_id:"other"}],
    edges: [{id:"review-deploy",source:"review",target:"deploy",kind:"dependency"}],
  };
  requests.mockImplementation(async (path:string) => {
    if(path.endsWith("/execution")) return {state:"active",version:13,plan_hash:"hash",nodes:[
      {node_id:"review",round:2,dispatch_epoch:3,issue_id:"child",state:"review",reason:"",allowed_actions:["accept","rework"]},
      {node_id:"deploy",round:2,issue_id:"other",state:"released",dependency_accepted:true},
    ]};
    if(path.endsWith("/config"))return {enabled:true,supports_node_only_rework:true};
    return [{...reference,active_graph:activeGraph}];
  });
  const view=mount();
  try {
    fireEvent.click(await screen.findByRole("button",{name:"Request rework"}));
    expect(screen.getByText(/The current owner keeps the task/)).toBeVisible();
    fireEvent.click(await screen.findByRole("radio",{name:"Redo this step only"}));
    expect(screen.queryByText(/The current owner keeps the task/)).toBeNull();
    fireEvent.change(screen.getByRole("textbox"),{target:{value:"Check disabled departments"}});
    fireEvent.click(screen.getByRole("button",{name:"View parent workflow"}));
    await screen.findByTestId("parent-canvas");
    fireEvent.keyDown(document.activeElement ?? document.body,{key:"Escape",code:"Escape"});
    await screen.findByTestId("workflow-child-progress");
    expect(screen.getByDisplayValue("Check disabled departments")).toBeVisible();
    expect(screen.getByRole("radio",{name:"Redo this step only"})).toBeChecked();
  } finally { view.unmount(); view.client.clear(); }
});
