import "../../test/workflow-i18n";
import type { ReactNode } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiError } from "@multica/core/api";
import { graphSchema, workflowExecutionSchema, type WorkflowExecution } from "@multica/core/seeyon/workflows";
import { WorkflowExecutionControls, WorkflowNodeExecutionControls } from "./execution-controls";
vi.mock("@multica/core/paths", async () => ({ ...await vi.importActual("@multica/core/paths"), useWorkspacePaths:()=>({issueDetail:(id:string)=>`/ws/issues/${id}`,runtimeDetail:(id:string)=>`/ws/runtimes/${id}`})}));
vi.mock("../../navigation",()=>({AppLink:({href,children,...props}:{href:string;children:ReactNode})=><a href={href} {...props}>{children}</a>}));
const request = vi.hoisted(() => vi.fn());
const notice = vi.hoisted(() => vi.fn());
vi.mock("sonner", () => ({ toast: { info: notice } }));
vi.mock("@multica/core/api", async () => ({ ...(await vi.importActual("@multica/core/api")), api: { requestJSON: request } }));
const wire = { state:"active",version:4,plan_hash:"hash",confirmed_by:"alice",nodes:[{node_id:"review",round:2,issue_id:"issue",state:"review",reason:""}],issue_facts:[{id:"issue",number:12,title:"Review",status:"in_review",revision:7}] };
const execution = () => workflowExecutionSchema.parse(wire);
function mountNode(data: WorkflowExecution = execution(), disabled = false, compact = false) {
  const client = new QueryClient({defaultOptions:{queries:{retry:false},mutations:{retry:false}}});
  return render(<QueryClientProvider client={client}><WorkflowNodeExecutionControls wsId="ws" referenceId="doc" nodeId="review" execution={data} disabled={disabled} compact={compact} /></QueryClientProvider>);
}
beforeEach(() => { request.mockReset().mockResolvedValue(wire); });
it("accepts the exact observed round and task revision", async () => {
  mountNode();
  fireEvent.click(screen.getByRole("button",{name:"Accept this round"}));
  await waitFor(() => expect(request).toHaveBeenCalledWith("/api/seeyon/workflows/references/doc/execution/accept",expect.objectContaining({method:"POST",body:JSON.stringify({version:4,round:2,node_id:"review",issue_revision:7})})));
});
it("sends an empty preview for a leaf and explains when concurrent changes reduced the scope", async () => {
  const graph = graphSchema.parse({ nodes: [{id:"review", title:"Review", description:"Check", assignee:null}], edges:[] });
  request.mockImplementation(async (path:string) => path.endsWith("/config")
    ? {enabled:true, supports_node_only_rework:true} : {...wire, rework_scope_reduced:true});
  const client = new QueryClient();
  render(<QueryClientProvider client={client}>
    <WorkflowNodeExecutionControls wsId="ws" referenceId="doc" nodeId="review" execution={execution()} graph={graph} disabled={false}/>
  </QueryClientProvider>);
  fireEvent.click(screen.getByRole("button",{name:"Request rework"}));
  fireEvent.change(screen.getByRole("textbox"), {target:{value:"Check the selected team"}});
  fireEvent.click(screen.getByRole("button",{name:"Confirm rework"}));
  await waitFor(() => expect(notice).toHaveBeenCalledWith(expect.stringContaining("Downstream progress is preserved")));
  const sent = request.mock.calls.find(([path]) => path.endsWith("/execution/rework"));
  expect(JSON.parse(sent![1].body)).toMatchObject({node_id:"review",observed_downstream_ids:[]});
});

it("waits for the initial scope choices without clearing the reason and includes manual descendants", async () => {
  const graph = graphSchema.parse({
    nodes: ["review","manual","test","other"].map(id => ({id,title:id,description:id,assignee:null})),
    edges: [
      {id:"a",source:"review",target:"manual",kind:"dependency"},
      {id:"b",source:"manual",target:"test",kind:"dependency"},
      {id:"c",source:"review",target:"other",kind:"feedback",label:"Revisit"},
    ],
  });
  const data = workflowExecutionSchema.parse({...wire,nodes:[
    ...wire.nodes,{node_id:"manual",state:"released",round:1},{node_id:"test",state:"accepted",round:1},
  ]});
  let resolve!: () => void;
  const loaded = new Promise<void>(done => {resolve=done;});
  request.mockImplementation(async (path:string) => {
    if (path.endsWith("/config")) { await loaded; return {enabled:true,supports_node_only_rework:true}; }
    return wire;
  });
  const client = new QueryClient();
  render(<QueryClientProvider client={client}>
    <WorkflowNodeExecutionControls wsId="ws" referenceId="doc" nodeId="review" execution={data} graph={graph} disabled={false}/>
  </QueryClientProvider>);
  fireEvent.click(screen.getByRole("button",{name:"Request rework"}));
  fireEvent.change(screen.getByRole("textbox"), {target:{value:"Check nested departments"}});
  expect(screen.getByRole("button",{name:"Confirm rework"})).toBeDisabled();
  resolve();
  expect(await screen.findByRole("radio",{name:"Redo this step only"})).toBeVisible();
  expect(screen.getByRole("textbox")).toHaveValue("Check nested departments");
  fireEvent.click(screen.getByRole("button",{name:"Confirm rework"}));
  await waitFor(() => expect(request.mock.calls.some(([path])=>path.endsWith("/execution/rework"))).toBe(true));
  const sent = request.mock.calls.find(([path]) => path.endsWith("/execution/rework"));
  expect(JSON.parse(sent![1].body)).toMatchObject({node_id:"review",observed_downstream_ids:["manual","test"]});
});

it("requires a reason and preserves it when rework is rejected", async () => {
  request.mockRejectedValue(new ApiError("changed",409,"",{code:"workflow_execution_conflict"}));
  mountNode();
  fireEvent.click(screen.getByRole("button",{name:"Request rework"}));
  expect(screen.getByRole("button",{name:"Confirm rework"})).toBeDisabled();
  fireEvent.change(screen.getByRole("textbox",{name:"What needs to change?"}),{target:{value:"Use the corrected requirement"}});
  fireEvent.click(screen.getByRole("button",{name:"Confirm rework"}));
  expect(await screen.findByRole("alert")).toHaveTextContent("The workflow or task changed");
  expect(screen.getByRole("textbox")).toHaveValue("Use the corrected requirement");
});
it("keeps the reason if an older server rejects manual descendants", async () => {
  request.mockRejectedValue(new ApiError("Manual control", 409, "Conflict", { code: "workflow_released_node_affected" }));
  mountNode();
  fireEvent.click(screen.getByRole("button", { name: "Request rework" }));
  fireEvent.change(screen.getByRole("textbox", { name: "What needs to change?" }), { target: { value: "Revise upstream requirements" } });
  fireEvent.click(screen.getByRole("button", { name: "Confirm rework" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("This server version cannot apply changes");
  expect(screen.getByRole("alert")).toHaveTextContent("Retry after the server is updated");
  expect(screen.getByRole("textbox")).toHaveValue("Revise upstream requirements");
});
it("does not offer writes on an inherited or locally edited workflow", () => {
  mountNode(execution(),true);
  expect(screen.getByText(/Awaiting acceptance/)).toBeInTheDocument();
  expect(screen.queryByRole("button")).not.toBeInTheDocument();
});
it("does not accept a task when the response lacks its revision", () => {
  const data=execution();delete data.issueFacts[0]!.revision;
  mountNode(data);
  expect(screen.getByRole("button",{name:"Accept this round"})).toBeDisabled();
});
it("does not enable operations for an unknown future execution state", () => {
  mountNode({...execution(),state:"future_state"});
  expect(screen.queryByRole("button")).not.toBeInTheDocument();
});
it("pauses using the current version and explains that running work continues", async () => {
  const client=new QueryClient();
  render(<QueryClientProvider client={client}><WorkflowExecutionControls wsId="ws" referenceId="doc" execution={execution()} isPending={false} isError={false} onRetry={vi.fn()} readOnly={false} dirty={false} /></QueryClientProvider>);
  expect(screen.getByText(/tasks already running continue/)).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button",{name:"Pause coordination"}));
  await waitFor(() => expect(request).toHaveBeenCalledWith("/api/seeyon/workflows/references/doc/execution/pause",expect.objectContaining({body:JSON.stringify({version:4})})));
});

it("explains missing project states instead of presenting an unexplained refusal", async () => {
  request.mockRejectedValue(new ApiError("missing states",409,"",{code:"workflow_project_statuses_required"}));
  const client=new QueryClient({defaultOptions:{mutations:{retry:false}}});
  render(<QueryClientProvider client={client}><WorkflowExecutionControls wsId="ws" referenceId="doc" execution={{...execution(),state:"unconfirmed"}} isPending={false} isError={false} onRetry={vi.fn()} readOnly={false} dirty={false} allowConfirm /></QueryClientProvider>);
  fireEvent.click(screen.getByRole("button",{name:"Confirm this plan"}));
  expect(await screen.findByRole("alert")).toHaveTextContent("Backlog, In progress and In review");
});

it("shows a persisted parent-creation blocker and retries only after the user's action", async () => {
  const client=new QueryClient({defaultOptions:{mutations:{retry:false}}});
  render(<QueryClientProvider client={client}><WorkflowExecutionControls wsId="ws" referenceId="doc" execution={{...execution(),blocker:"workflow_coordinator_required"}} isPending={false} isError={false} onRetry={vi.fn()} readOnly={false} dirty={false} /></QueryClientProvider>);
  expect(screen.getByRole("alert")).toHaveTextContent("Mika is unavailable");
  expect(request).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button",{name:"Retry coordination"}));
  await waitFor(() => expect(request).toHaveBeenCalledWith("/api/seeyon/workflows/references/doc/execution/reconcile",expect.objectContaining({body:JSON.stringify({version:4})})));
});

it("honors node allowed actions and sends takeover and same-round retry commands", async () => {
  const data=execution();
  data.nodes[0]!.allowedActions=["takeover","retry"];
  mountNode(data);
  expect(screen.queryByRole("button",{name:"Accept this round"})).not.toBeInTheDocument();
  expect(screen.queryByRole("button",{name:"Request rework"})).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button",{name:"Take over manually"}));
  expect(request).not.toHaveBeenCalled();
  fireEvent.click(within(screen.getByRole("alertdialog")).getByRole("button",{name:"Take over manually"}));
  await waitFor(() => expect(request).toHaveBeenCalledWith(expect.stringContaining("/takeover"),expect.objectContaining({body:JSON.stringify({version:4,round:2,node_id:"review"})})));
  await waitFor(() => expect(screen.getByRole("button",{name:"Retry this round"})).toBeEnabled());
  fireEvent.click(screen.getByRole("button",{name:"Retry this round"}));
  await waitFor(() => expect(request).toHaveBeenCalledWith(expect.stringContaining("/retry"),expect.objectContaining({body:JSON.stringify({version:4,round:2,node_id:"review"})})));
});

it("does not infer a write permission from active state when actions are explicitly empty", () => {
  const client=new QueryClient();
  render(<QueryClientProvider client={client}><WorkflowExecutionControls wsId="ws" referenceId="doc" execution={{...execution(),allowedActions:[]}} isPending={false} isError={false} onRetry={vi.fn()} readOnly={false} dirty={false} /></QueryClientProvider>);
  expect(screen.queryByRole("button",{name:"Pause coordination"})).not.toBeInTheDocument();
});

it("keeps ordinary refresh read-only and separate from retrying abandoned operations",()=>{
  const client=new QueryClient(),refresh=vi.fn();
  render(<QueryClientProvider client={client}><WorkflowExecutionControls wsId="ws" referenceId="doc" execution={{...execution(),blocker:"workflow_coordinator_required"}} isPending={false} isError={false} onRetry={refresh} readOnly={false} dirty={false} /></QueryClientProvider>);
  fireEvent.click(screen.getByRole("button",{name:"Refresh progress"}));
  expect(refresh).toHaveBeenCalledOnce();
  expect(request).not.toHaveBeenCalled();
  expect(screen.getByText(/Retries only the current operation/)).toBeInTheDocument();
});

it("offers authorization recovery on an already started execution without reconfirming the plan",async()=>{
  const client=new QueryClient({defaultOptions:{mutations:{retry:false}}});
  const data={...execution(),authorizationRequired:true,allowedActions:["authorize","reconcile"]};
  render(<QueryClientProvider client={client}><WorkflowExecutionControls wsId="ws" referenceId="doc" execution={data} isPending={false} isError={false} onRetry={vi.fn()} readOnly={false} dirty={false} /></QueryClientProvider>);
  expect(screen.queryByRole("button",{name:"Confirm this plan"})).not.toBeInTheDocument();
  expect(screen.getByText(/Future runs of the applied plan use your identity/)).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button",{name:"Continue with my authorization"}));
  await waitFor(()=>expect(request).toHaveBeenCalledWith(expect.stringContaining("/execution/confirm"),expect.objectContaining({body:JSON.stringify({plan_hash:"hash",authorize_execution:true})})));
});

it("does not request another confirmation for an already started changed plan",()=>{
  const client=new QueryClient();
  render(<QueryClientProvider client={client}><WorkflowExecutionControls wsId="ws" referenceId="doc" execution={{...execution(),planChanged:true,allowedActions:["pause"]}} isPending={false} isError={false} onRetry={vi.fn()} readOnly={false} dirty={false} allowConfirm /></QueryClientProvider>);
  expect(screen.queryByRole("button",{name:"Confirm this plan"})).not.toBeInTheDocument();
  expect(screen.getByRole("button",{name:"Pause coordination"})).toBeEnabled();
  expect(screen.getByText(/Applied changes take effect automatically/)).toBeInTheDocument();
  expect(screen.queryByText(/originally confirmed/)).not.toBeInTheDocument();
});


it("allows a server-authorized resume while a plan update is being synchronized",async()=>{
  const client=new QueryClient({defaultOptions:{mutations:{retry:false}}});
  render(<QueryClientProvider client={client}><WorkflowExecutionControls wsId="ws" referenceId="doc" execution={{...execution(),state:"paused",planChanged:true,allowedActions:["resume"]}} isPending={false} isError={false} onRetry={vi.fn()} readOnly={false} dirty={false} allowConfirm /></QueryClientProvider>);
  fireEvent.click(screen.getByRole("button",{name:"Resume coordination"}));
  await waitFor(()=>expect(request).toHaveBeenCalledWith(expect.stringContaining("/resume"),expect.objectContaining({body:JSON.stringify({version:4})})));
  expect(screen.queryByRole("button",{name:"Confirm this plan"})).not.toBeInTheDocument();
});

it("shows an applied update waiting for runs as status instead of a coordination failure",()=>{
  const client=new QueryClient();
  const data={...execution(),blocker:"",planUpdatePending:true,pendingRevision:8,planChanged:true,allowedActions:["reconcile"]};
  render(<QueryClientProvider client={client}><WorkflowExecutionControls wsId="ws" referenceId="doc" execution={data} isPending={false} isError={false} onRetry={vi.fn()} readOnly={false} dirty={false} allowConfirm /></QueryClientProvider>);
  expect(screen.getByRole("status")).toHaveTextContent("Waiting for affected runs to finish");
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  expect(screen.getByRole("button",{name:"Retry coordination"})).toBeEnabled();
  expect(screen.queryByRole("button",{name:"Confirm this plan"})).not.toBeInTheDocument();
});

it("does not label a pending rework receipt as failed even for an older non-success response",async()=>{
  request.mockRejectedValue(new ApiError("pending",409,"",{code:"workflow_plan_update_pending"}));
  mountNode();
  fireEvent.click(screen.getByRole("button",{name:"Request rework"}));
  fireEvent.change(screen.getByRole("textbox",{name:"What needs to change?"}),{target:{value:"Verify the updated contract"}});
  fireEvent.click(screen.getByRole("button",{name:"Confirm rework"}));
  expect(await screen.findByRole("status")).toHaveTextContent("Waiting for affected runs to finish");
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
});

it("explains manual takeover in a real confirmation and cancellation makes no request",()=>{
  const data=execution();data.nodes[0]!.allowedActions=["takeover"];
  mountNode(data);
  fireEvent.click(screen.getByRole("button",{name:"Take over manually"}));
  const confirmation=screen.getByRole("alertdialog");
  expect(confirmation).toHaveTextContent("Taking over releases this issue from automatic coordination");
  expect(request).not.toHaveBeenCalled();
  fireEvent.click(within(confirmation).getByRole("button",{name:"Cancel"}));
  expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
  expect(request).not.toHaveBeenCalled();
});


it("confirms only the explicitly reviewed stopped run and keeps the dialog open until success",async()=>{
  const data=workflowExecutionSchema.parse({...wire,plan_update_pending:true,allowed_actions:["reconcile"],waiting_runs:[{task_id:"run-12345678",node_id:"review",issue_id:"issue",issue_identifier:"WORK-12",agent_name:"Frontend",runtime_label:"Shared Codex",dispatched_at:"2026-11-12T12:00:00.123456Z",can_confirm_stopped:true}]});
  const client=new QueryClient({defaultOptions:{mutations:{retry:false}}});
  render(<QueryClientProvider client={client}><WorkflowExecutionControls wsId="ws" referenceId="doc" execution={data} isPending={false} isError={false} onRetry={vi.fn()} readOnly={false} dirty={false}/></QueryClientProvider>);
  fireEvent.click(screen.getByRole("button",{name:"Confirm stopped and continue"}));
  const dialog=screen.getByRole("alertdialog");
  expect(dialog).toHaveTextContent("First verify on the runtime machine");
  expect(dialog).toHaveTextContent("Frontend · Shared Codex · WORK-12");
  expect(request).not.toHaveBeenCalled();
  fireEvent.click(within(dialog).getByRole("button",{name:"Cancel"}));
  expect(request).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button",{name:"Confirm stopped and continue"}));
  let resolve!:(value:unknown)=>void;
  request.mockImplementationOnce(()=>new Promise(done=>{resolve=done;}));
  fireEvent.click(within(screen.getByRole("alertdialog")).getByRole("button",{name:"Confirm stopped and continue"}));
  await waitFor(()=>expect(request).toHaveBeenCalledWith(expect.stringContaining("/execution/reconcile"),expect.objectContaining({body:JSON.stringify({version:4,confirmed_stops:[{task_id:"run-12345678",dispatched_at:"2026-11-12T12:00:00.123456Z"}]})})));
  expect(screen.getByRole("alertdialog")).toBeInTheDocument();
  expect(within(screen.getByRole("alertdialog")).getByRole("button",{name:"Confirm stopped and continue"})).toBeDisabled();
  resolve(wire);
  await waitFor(()=>expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument());
});

it("limits a child canvas's stop confirmation to its current node while showing other waiting runs",()=>{
  const data=workflowExecutionSchema.parse({...wire,plan_update_pending:true,allowed_actions:["reconcile"],waiting_runs:[{task_id:"own-run",node_id:"review",issue_id:"issue",agent_name:"Current worker",dispatched_at:"2026-11-12T12:00:00Z",can_confirm_stopped:true},{task_id:"peer-run",node_id:"peer",issue_id:"other",agent_name:"Peer worker",dispatched_at:"2026-11-12T12:00:00Z",can_confirm_stopped:true}]});
  const client=new QueryClient();
  render(<QueryClientProvider client={client}><WorkflowExecutionControls wsId="ws" referenceId="doc" execution={data} isPending={false} isError={false} onRetry={vi.fn()} readOnly allowRecovery nodeActionIssueId="issue" dirty={false}/></QueryClientProvider>);
  expect(screen.getByText("Peer worker")).toBeInTheDocument();
  expect(screen.getAllByRole("button",{name:"Confirm stopped and continue"})).toHaveLength(1);
  fireEvent.click(screen.getByRole("button",{name:"Confirm stopped and continue"}));
  expect(screen.getByRole("alertdialog")).toHaveTextContent("Current worker");
  expect(screen.getByRole("alertdialog")).not.toHaveTextContent("Peer worker");
});


it("recovers authorization for the applied plan while preserving unsaved local edits",async()=>{
  const data={...execution(),authorizationRequired:true,allowedActions:["authorize"]};
  const client=new QueryClient({defaultOptions:{mutations:{retry:false}}});
  render(<QueryClientProvider client={client}><WorkflowExecutionControls wsId="ws" referenceId="doc" execution={data} isPending={false} isError={false} onRetry={vi.fn()} readOnly={false} dirty /></QueryClientProvider>);
  const button=screen.getByRole("button",{name:"Continue with my authorization"});
  expect(button).toBeEnabled();
  expect(screen.getByText(/Future runs of the applied plan/)).toBeInTheDocument();
  fireEvent.click(button);
  await waitFor(()=>expect(request).toHaveBeenCalledWith(expect.stringContaining("/execution/confirm"),expect.objectContaining({body:JSON.stringify({plan_hash:"hash",authorize_execution:true})})));
  expect(request).toHaveBeenCalledTimes(1);
});


it("shows merged rework requirements without pretending they were delivered to the current model",()=>{
  const data=workflowExecutionSchema.parse({...wire,nodes:[{...wire.nodes[0],state:"running",rework_requests:["Preserve the earlier API contract","Add pagination boundary coverage"]}]});
  mountNode(data,true);
  const requirements=screen.getByRole("region",{name:"Rework requirements for this round"});
  expect(requirements).toHaveTextContent("Preserve the earlier API contract");
  expect(requirements).toHaveTextContent("Add pagination boundary coverage");
  expect(screen.queryByRole("button")).not.toBeInTheDocument();
});


it("labels each supplemental request only with its own delivery receipt", () => {
  const deliveries = [
    { reason: "Add a boundary test", status: "pending" },
    { reason: "Cover archived departments", status: "delivered" },
    { reason: "Check pagination", status: "failed" },
    { reason: "Include subdepartments", status: "not_delivered" },
  ];
  const node = { ...wire.nodes[0], state: "running", rework_requests: ["Original requirement", ...deliveries.map(item => item.reason)], rework_deliveries: deliveries };
  mountNode(workflowExecutionSchema.parse({ ...wire, nodes: [node] }), true);
  const list = within(screen.getByRole("region", { name: "Rework requirements for this round" }));
  const rows = list.getAllByRole("listitem");
  expect(rows).toHaveLength(5);
  expect(rows[0]).toHaveTextContent(/^Original requirement$/);
  for (const [index, label] of ["Awaiting delivery to this run", "Delivered to this run", "Delivery failed. This run did not receive it.", "This run did not receive it."].entries()) {
    expect(rows[index + 1]).toHaveTextContent(deliveries[index]!.reason);
    expect(within(rows[index + 1]!).getByText(label, {exact: true})).toBeVisible();
  }
});


it.each([false, true])("shows supplemental feedback on the compact card when receipts are present (%s)", hasReceipt => {
  const reason = "Check inactive departments";
  const node = { ...wire.nodes[0], rework_requests: [reason],
    ...(hasReceipt ? { rework_deliveries: [{ reason, status: "pending" }] } : {}) };
  mountNode(workflowExecutionSchema.parse({ ...wire, nodes: [node] }), true, true);
  const panel = screen.getByText("Rework requirements for this round (1)").closest("details");
  expect(panel?.open).toBe(hasReceipt);
  if (hasReceipt) expect(screen.getByText("Awaiting delivery to this run")).toBeVisible();
});

it("keeps an open amendment on its original turn when the delivery arrives while typing", async () => {
  const client = new QueryClient();
  const card = (running: boolean) => {
    const data = workflowExecutionSchema.parse({ ...wire, nodes: [{
      ...wire.nodes[0], state: running ? "running" : "accepted", allowed_actions: ["rework"],
      dispatch_epoch: 3, rework_pending_delivery: running,
    }] });
    return <QueryClientProvider client={client}><WorkflowNodeExecutionControls wsId="ws" referenceId="doc" nodeId="review" execution={data} disabled={false} /></QueryClientProvider>;
  };
  const { rerender } = render(card(true));
  fireEvent.click(screen.getByRole("button", { name: "Add a rework requirement" }));
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "Check disabled departments" } });
  rerender(card(false));
  fireEvent.click(screen.getByRole("button", { name: "Save requirement" }));
  await waitFor(() => expect(request).toHaveBeenCalledWith("/api/seeyon/workflows/references/doc/execution/rework",
    expect.objectContaining({ method: "POST", body: expect.stringContaining('"amendment":true') })));
});

it("retains the draft as an amendment if a teammate already queued this round", async () => {
  const client = new QueryClient();
  const card = (queued: boolean) => {
    const data = workflowExecutionSchema.parse({ ...wire, nodes: [{
      ...wire.nodes[0], allowed_actions:["rework"], dispatch_epoch: 3,
      pending_rework_requests: queued ? ["Verify nested departments"] : [],
    }] });
    return <QueryClientProvider client={client}><WorkflowNodeExecutionControls wsId="ws" referenceId="doc" nodeId="review" execution={data} disabled={false} /></QueryClientProvider>;
  };
  const { rerender } = render(card(false));
  fireEvent.click(screen.getByRole("button", { name:"Request rework" }));
  fireEvent.change(screen.getByRole("textbox"), { target:{value:"Also check disabled departments"} });
  rerender(card(true));
  expect(screen.getByRole("textbox")).toHaveValue("Also check disabled departments");
  fireEvent.click(screen.getByRole("button", {name:"Save requirement"}));
  await waitFor(() => expect(request).toHaveBeenCalledWith("/api/seeyon/workflows/references/doc/execution/rework",
    expect.objectContaining({method:"POST",body:expect.stringContaining('"amendment":true')})));
});
