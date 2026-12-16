import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { workflowApi, workflowStatusContexts } from "@multica/core/seeyon/workflows";
import { ApiError } from "@multica/core/api";
import { renderWithI18n } from "../../test/i18n";
import { WorkflowBoardWait, WorkflowBoardWaits } from "./board-wait";
import { useWorkflowStatusChoice } from "./status-choice";
import { WorkflowStatusOptions, WorkflowStatusRows } from "./status-intent";

vi.mock("@multica/core/seeyon/workflows", async original => ({
  ...await original<typeof import("@multica/core/seeyon/workflows")>(),
  workflowStatusContexts: vi.fn(),
}));
vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({ categoryOf: (key: string) => ["done","delivered"].includes(key) ? "done" : "started" }),
}));
const node = { issue_id:"issue", document_id:"doc", node_id:"review", round:2, dispatch_epoch:3, issue_revision:19, state:"review" };
const write = vi.fn();
function Drag({ status = "in_review" }: { status?: string }) {
  const flow = useWorkflowStatusChoice("ws");
  return <><button onClick={() => {void flow.choose([{id:"issue",status}],"done",write);}}>Drop</button>{flow.dialog}</>;
}
function mount(component: React.ReactNode) {
  return renderWithI18n(<QueryClientProvider client={new QueryClient({defaultOptions:{queries:{retry:false}}})}>{component}</QueryClientProvider>);
}
beforeEach(() => {
  write.mockReset();
  vi.mocked(workflowStatusContexts).mockReset().mockResolvedValue([node]);
  vi.spyOn(workflowApi,"config").mockResolvedValue({enabled:true,supports_status_intent:true});
});
it("waits before committing a managed drop, and cancels without writing",async () => {
  mount(<Drag/>);
  fireEvent.click(screen.getByText("Drop"));
  fireEvent.click(await screen.findByRole("button",{name:"Cancel"}));
  expect(write).not.toHaveBeenCalled();
  fireEvent.click(screen.getByText("Drop"));
  fireEvent.click(await screen.findByRole("button",{name:"Only update task status"}));
  expect(write).toHaveBeenCalledExactlyOnceWith({workflow_status_intent:"status_only",workflow_node_id:"review",workflow_document_id:"doc",workflow_node_round:2,workflow_dispatch_epoch:3});
});
it("moves ordinary issues and older-server tasks using existing request semantics",async () => {
  vi.mocked(workflowStatusContexts).mockResolvedValue([]);
  const ui=mount(<Drag/>);
  fireEvent.click(screen.getByText("Drop"));
  await waitFor(()=>expect(write).toHaveBeenCalledExactlyOnceWith({}));
  expect(workflowStatusContexts).toHaveBeenCalledWith(["issue"]);
  ui.unmount(); write.mockReset();
  vi.mocked(workflowStatusContexts).mockClear();
  vi.spyOn(workflowApi,"config").mockResolvedValue({enabled:true});
  mount(<Drag/>); fireEvent.click(screen.getByText("Drop"));
  await waitFor(()=>expect(write).toHaveBeenCalledExactlyOnceWith({}));
  expect(workflowStatusContexts).not.toHaveBeenCalled();
});
it("can reopen a node even when its board is already in progress",async () => {
  vi.mocked(workflowStatusContexts).mockResolvedValue([{...node,state:"accepted",status_disposition:"accepted_preserved"}]);
  mount(<WorkflowStatusOptions workspaceId="ws" ids={["issue"]} single status="in_progress" ongoing="in_progress" done="done" apply={write}/>);
  fireEvent.click(await screen.findByRole("button",{name:"Reopen this workflow step"}));
  expect(write).toHaveBeenCalledExactlyOnceWith({status:"in_progress",workflow_status_intent:"advance",workflow_node_id:"review",workflow_document_id:"doc",workflow_node_round:2,workflow_dispatch_epoch:3,workflow_issue_revision:19});
});
it("retains a deferred result when renaming a done status and supports servers without workflow routes",async () => {
  const view = mount(<Drag status="delivered"/>);
  fireEvent.click(screen.getByText("Drop"));
  expect(write).toHaveBeenCalledExactlyOnceWith({});
  expect(workflowStatusContexts).not.toHaveBeenCalled();
  view.unmount(); write.mockReset();
  vi.spyOn(workflowApi,"config").mockRejectedValue(new ApiError("Not found",404,"Not found"));
  mount(<Drag/>); fireEvent.click(screen.getByText("Drop"));
  await waitFor(()=>expect(write).toHaveBeenCalledExactlyOnceWith({}));
});

it("advances each selected deferred delivery using its own observation", async () => {
  const held = {...node, status_disposition:"deferred"};
  vi.mocked(workflowStatusContexts).mockResolvedValue([held, {...held, issue_id:"second", node_id:"second-review", issue_revision:23}]);
  mount(<WorkflowStatusOptions workspaceId="ws" ids={["issue","second","ordinary"]} single={false} status="done" done="done" apply={write}/>);
  fireEvent.click(await screen.findByRole("button",{name:"Accept and advance"}));
  const updates = write.mock.calls[0]?.[0];
  expect(updates.workflow_observations.issue.workflow_issue_revision).toBe(19);
  expect(updates.workflow_observations.second.workflow_issue_revision).toBe(23);
  expect(updates.workflow_observations.ordinary).toBeUndefined();
});

function DirectStatus() {
  return <WorkflowStatusRows workspaceId="ws" issueId="issue" status="in_review">
    {selection => {
      const { select, consequence } = selection("done", true, write);
      return <button onClick={select}>Done {consequence}</button>;
    }}
  </WorkflowStatusRows>;
}

it("explains completion in the native menu and submits the delivery the user saw", async () => {
  mount(<DirectStatus/>);
  fireEvent.click(await screen.findByRole("button",{name:"Done Complete and advance"}));
  expect(write).toHaveBeenCalledExactlyOnceWith({workflow_status_intent:"advance",workflow_node_id:"review",workflow_document_id:"doc",workflow_node_round:2,workflow_dispatch_epoch:3,workflow_issue_revision:19});
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("resolves the workflow before a quick click can silently start successors", async () => {
  mount(<DirectStatus/>);
  fireEvent.click(screen.getByRole("button",{name:"Done"}));
  expect(write).not.toHaveBeenCalled();
  fireEvent.click(await screen.findByRole("button",{name:"Only update task status"}));
  expect(write.mock.calls[0]?.[0].workflow_status_intent).toBe("status_only");
});

it("keeps ordinary status changes a single direct update", async () => {
  vi.mocked(workflowStatusContexts).mockResolvedValue([]);
  mount(<DirectStatus/>);
  fireEvent.click(screen.getByRole("button",{name:"Done"}));
  await waitFor(()=>expect(write).toHaveBeenCalledExactlyOnceWith({}));
});

it("shows waiting on the actual downstream card and clears it when execution resumes", async () => {
  const client = new QueryClient({defaultOptions:{queries:{retry:false}}});
  vi.mocked(workflowStatusContexts).mockResolvedValue([{...node,state:"waiting"}]);
  const issues = [{id:"parent",parent_issue_id:null},{id:"issue",parent_issue_id:"parent"},{id:"other",parent_issue_id:"parent"}];
  renderWithI18n(<QueryClientProvider client={client}>
    <WorkflowBoardWaits wsId="ws" issues={issues}>
      {issues.map(i=><div data-testid={i.id} key={i.id}><WorkflowBoardWait issueId={i.id}/></div>)}
    </WorkflowBoardWaits>
  </QueryClientProvider>);
  expect(await screen.findByText(/Round 2 · Waiting for upstream/)).toBeVisible();
  expect(screen.getByTestId("other")).toBeEmptyDOMElement();
  expect(workflowStatusContexts).toHaveBeenCalledExactlyOnceWith(["issue","other"]);
  vi.mocked(workflowStatusContexts).mockResolvedValue([{...node,state:"running"}]);
  await client.invalidateQueries({queryKey:["workspaces","ws","seeyon-workflows","status-contexts"]});
  await waitFor(()=>expect(screen.getByTestId("issue")).toBeEmptyDOMElement());
  expect(write).not.toHaveBeenCalled();
});
