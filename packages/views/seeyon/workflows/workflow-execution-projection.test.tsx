import { expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within, act } from "@testing-library/react";
import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderWithI18n } from "../../test/i18n";
import { documentSchema, workflowExecutionSchema, workflowKeys } from "@multica/core/seeyon/workflows";
import { ApiError } from "@multica/core/api";
import { WorkflowDialog } from "./workflow-dialog";
const requests=vi.hoisted(()=>vi.fn());
const getIssue=vi.hoisted(()=>vi.fn());
vi.mock("@multica/core/api",async()=>({...(await vi.importActual("@multica/core/api")),api:{
  requestJSON:requests,getIssue,listMembers:async()=>[],listAgents:async()=>[],listSquads:async()=>[],getAssigneeFrequency:async()=>[],listIssueStatuses:async()=>({statuses:[]}),
}}));
vi.mock("../../common/actor-avatar",()=>({ActorAvatar:()=>null}));
vi.mock("@multica/core/hooks",()=>({useWorkspaceId:()=>"ws"}));
vi.mock("@multica/core/auth",()=>({useAuthStore:(selector:(state:unknown)=>unknown)=>selector({user:{id:"alice"}})}));
vi.mock("@multica/core/paths", async () => ({ ...await vi.importActual("@multica/core/paths"), useWorkspacePaths:()=>({issueDetail:(id:string)=>`/ws/issues/${id}`})}));
vi.mock("../../navigation",()=>({AppLink:({href,children,...props}:{href:string;children:ReactNode;newTabTitle?:string})=>{const {newTabTitle:_title,...rest}=props;return <a href={href} {...rest}>{children}</a>;}}));
vi.mock("../../projects/components/project-picker",()=>({ProjectPicker:()=>null}));

it("projects a newly created child into the unchanged document's node and inspector without editing its draft",async()=>{
  const document=documentSchema.parse({id:"doc",workspace_id:"ws",kind:"reference",name:"Plan",version:7,active_revision:1,graph:{nodes:[{id:"node",title:"Deliver",description:"Implement",assignee:{type:"member",id:"alice"},position:{x:0,y:0}}],edges:[]},created_at:"now",updated_at:"now"});
  const initial=workflowExecutionSchema.parse({state:"active",version:1,plan_hash:"plan",confirmed_by:"alice",nodes:[{node_id:"node",round:1,state:"ready"}],issue_facts:[]});
  const next={state:"active",version:1,plan_hash:"plan",confirmed_by:"alice",nodes:[{node_id:"node",round:1,state:"running",issue_id:"created-child"}],issue_facts:[{id:"created-child",number:42,identifier:"WS-42",title:"Newly dispatched",status:"in_progress",revision:1}]};
  const client=new QueryClient({defaultOptions:{queries:{retry:false,staleTime:Infinity}}});
  client.setQueryData(workflowKeys.execution("ws","doc"),initial);
  requests.mockImplementation(async(path:string)=>path.endsWith("/execution")?next:[]);
  const change=vi.fn();
  renderWithI18n(<QueryClientProvider client={client}><WorkflowDialog wsId="ws" document={document} highlightIssueId="created-child" onDraftChange={change} onClose={vi.fn()} onSaved={vi.fn()} /></QueryClientProvider>);
  expect(await screen.findByText("Not dispatched")).toBeInTheDocument();
  await act(async()=>{client.setQueryData(workflowKeys.execution("ws","doc"),workflowExecutionSchema.parse(next));});
  await waitFor(()=>expect(screen.queryByText("Not dispatched")).not.toBeInTheDocument());
  const node=screen.getByTestId("rf__node-node");
  expect(within(node).getByRole("link",{hidden:true})).toHaveAttribute("href","/ws/issues/WS-42");
  expect(screen.getByRole("link",{name:"Open issue: WS-42"})).toHaveAttribute("href","/ws/issues/WS-42");
  expect(screen.getByText("Current issue")).toBeInTheDocument();
  expect(screen.getByRole("combobox",{name:"Node details"})).toHaveValue("node");
  expect(screen.getByText("Version 7")).toBeInTheDocument();
  expect(document.version).toBe(7);
  expect(document.graph.nodes[0]?.issueId).toBeUndefined();
  expect(change.mock.calls.every(([draft])=>!draft.dirty && draft.baseVersion === 7 && !draft.graph.nodes[0].issueId)).toBe(true);
  expect(getIssue).not.toHaveBeenCalled();
  client.clear();
});

it.each(["blocked","waiting","accepted","retired","released"])("renders a cleared authoritative link accurately for %s without reviving a stale graph link",async(state)=>{
  const document=documentSchema.parse({id:"cleared-doc",workspace_id:"ws",kind:"reference",name:"Plan",version:7,active_revision:1,graph:{nodes:[{id:"node",title:"Deliver",description:"Implement",assignee:{type:"member",id:"alice"},issue_id:"stale-child",position:{x:0,y:0}}],edges:[]},created_at:"now",updated_at:"now"});
  const execution=workflowExecutionSchema.parse({state:"active",version:1,plan_hash:"plan",confirmed_by:"alice",nodes:[{node_id:"node",round:1,state,issue_id:null}],issue_facts:[]});
  const client=new QueryClient({defaultOptions:{queries:{retry:false,staleTime:Infinity}}});
  client.setQueryData(workflowKeys.execution("ws","cleared-doc"),execution);
  getIssue.mockClear();
  renderWithI18n(<QueryClientProvider client={client}><WorkflowDialog wsId="ws" document={document} onClose={vi.fn()} onSaved={vi.fn()}/></QueryClientProvider>);
  fireEvent.change(screen.getByRole("combobox",{name:"Node details"}),{target:{value:"node"}});
  const label=["accepted","retired","released"].includes(state) ? "Linked issue is unavailable" : "Not dispatched";
  expect(await screen.findAllByText(label)).toHaveLength(2);
  if (state === "accepted") expect(screen.queryByText("Not dispatched")).not.toBeInTheDocument();
  expect(screen.getByRole("dialog").querySelector('a[href="/ws/issues/stale-child"]')).toBeNull();
  expect(document.graph.nodes[0]?.issueId).toBe("stale-child");
  expect(getIssue).not.toHaveBeenCalled();
  client.clear();
});

function nodeAcceptanceFixture() {
  const graph = {
    nodes: ["current", "other"].map((id, index) => ({ id, title: id, description: "Review the result", assignee: { type: "member", id: "alice" }, issue_id: `issue-${id}`, position: { x: index * 280, y: 0 } })),
    edges: [],
  };
  const document = documentSchema.parse({ id: "accept-doc", workspace_id: "ws", issue_id: "parent", kind: "reference", name: "Shared plan", version: 7, active_revision: 1, graph, active_graph: graph, created_at: "now", updated_at: "now" });
  const wire = { state: "active", version: 3, plan_hash: "plan", confirmed_by: "another-member", allowed_actions: ["pause", "confirm"], nodes: graph.nodes.map((node) => ({ node_id: node.id, round: 2, state: "review", issue_id: node.issue_id, allowed_actions: ["accept", "rework", "takeover", "retry"] })), issue_facts: graph.nodes.map((node) => ({ id: node.issue_id, status: "in_review", revision: 9 })) };
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  client.setQueryData(workflowKeys.execution("ws", document.id), workflowExecutionSchema.parse(wire));
  requests.mockReset().mockImplementation(async (path: string) => path.endsWith("/execution") || path.endsWith("/accept") ? wire : []);
  return { document, wire, client };
}

it("accepts the current child from a read-only canvas without exposing flow edits or other controls", async () => {
  const { document, client } = nodeAcceptanceFixture();
  const saved = vi.fn(), changed = vi.fn();
  renderWithI18n(<QueryClientProvider client={client}><WorkflowDialog wsId="ws" document={document} readOnly highlightIssueId="issue-current" nodeActionIssueId="issue-current" onClose={vi.fn()} onSaved={saved} onDraftChange={changed} /></QueryClientProvider>);
  try {
    expect(screen.getByLabelText("Workflow name")).toBeDisabled();
    expect(screen.getByLabelText(/Title/)).toBeDisabled();
    for (const name of ["Add node", "Save draft", "Save and attach", "Pause coordination", "Confirm this plan", "Retry this round", "Take over manually"]) {
      expect(screen.queryByRole("button", { name })).not.toBeInTheDocument();
    }
    expect(screen.getByRole("button", { name: "Request rework" })).toBeInTheDocument();
    fireEvent.change(screen.getByRole("combobox", { name: "Node details" }), { target: { value: "other" } });
    expect(screen.queryByRole("button", { name: "Accept this round" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Request rework" })).not.toBeInTheDocument();
    fireEvent.change(screen.getByRole("combobox", { name: "Node details" }), { target: { value: "current" } });
    fireEvent.click(screen.getByRole("button", { name: "Accept this round" }));
    await waitFor(() => expect(requests).toHaveBeenCalledWith("/api/seeyon/workflows/references/accept-doc/execution/accept", expect.objectContaining({ method: "POST", body: JSON.stringify({ version: 3, round: 2, node_id: "current", issue_revision: 9 }) })));
    expect(saved).not.toHaveBeenCalled();
    expect(changed.mock.calls.every(([draft]) => !draft.dirty)).toBe(true);
    expect(document.graph.nodes[0]?.title).toBe("current");
  } finally { client.clear(); }
});

it("requests rework inside the current read-only child and retains the reason on a version conflict", async () => {
  const { document, wire, client } = nodeAcceptanceFixture();
  requests.mockImplementation(async (path: string) => {
    if (path.endsWith("/rework")) throw new ApiError("conflict", 409, "", { code: "workflow_execution_version_conflict" });
    return path.endsWith("/execution") ? wire : [];
  });
  const saved=vi.fn();
  renderWithI18n(<QueryClientProvider client={client}><WorkflowDialog wsId="ws" document={document} readOnly highlightIssueId="issue-current" nodeActionIssueId="issue-current" onClose={vi.fn()} onSaved={saved} /></QueryClientProvider>);
  try {
    fireEvent.click(screen.getByRole("button", { name: "Request rework" }));
    fireEvent.change(screen.getByRole("textbox", { name: "What needs to change?" }), { target: { value: "Use the corrected contract" } });
    fireEvent.click(screen.getByRole("button", { name: "Confirm rework" }));
    await waitFor(() => expect(requests).toHaveBeenCalledWith("/api/seeyon/workflows/references/accept-doc/execution/rework", expect.objectContaining({ method: "POST" })));
    const input=requests.mock.calls.find(([path])=>String(path).endsWith("/rework"))?.[1];
    expect(JSON.parse(input.body)).toEqual({version:3,node_id:"current",round:2,issue_revision:9,reason:"Use the corrected contract",observed_downstream_ids:[]});
    expect(await screen.findByRole("alert")).toHaveTextContent("The workflow or task changed");
    expect(screen.getByRole("textbox", { name: "What needs to change?" })).toHaveValue("Use the corrected contract");
    expect(screen.getByLabelText(/Title/)).toBeDisabled();
    expect(saved).not.toHaveBeenCalled();
    expect(document.graph.nodes[0]?.title).toBe("current");
  } finally { client.clear(); }
});

it("keeps a child rework reason while another member applies a new plan version", async () => {
  const { document, client } = nodeAcceptanceFixture();
  const view = (doc: typeof document) => <QueryClientProvider client={client}><WorkflowDialog wsId="ws" document={doc} readOnly highlightIssueId="issue-current" nodeActionIssueId="issue-current" onClose={vi.fn()} onSaved={vi.fn()} /></QueryClientProvider>;
  const mounted = renderWithI18n(view(document));
  try {
    fireEvent.click(screen.getByRole("button", { name: "Request rework" }));
    fireEvent.change(screen.getByRole("textbox", { name: "What needs to change?" }), { target: { value: "Keep my correction while the plan refreshes" } });
    mounted.rerender(view({ ...document, version: 8, name: "Updated plan" }));
    expect(await screen.findByRole("textbox", { name: "What needs to change?" })).toHaveValue("Keep my correction while the plan refreshes");
    expect(screen.getByLabelText("Workflow name")).toHaveValue("Updated plan");
  } finally { client.clear(); }
});

it("retains a child rework draft across a new round and a removed graph node", async () => {
  const { document, wire, client } = nodeAcceptanceFixture();
  const view = (doc: typeof document) => <QueryClientProvider client={client}><WorkflowDialog wsId="ws" document={doc} readOnly highlightIssueId="issue-current" nodeActionIssueId="issue-current" onClose={vi.fn()} onSaved={vi.fn()} /></QueryClientProvider>;
  const mounted=renderWithI18n(view(document));
  try {
    fireEvent.click(screen.getByRole("button",{name:"Request rework"}));
    fireEvent.change(screen.getByRole("textbox",{name:"What needs to change?"}),{target:{value:"Retain this correction after the update"}});
    await act(async()=>client.setQueryData(workflowKeys.execution("ws",document.id),workflowExecutionSchema.parse({...wire,nodes:wire.nodes.map((node)=>({...node,round:3}))})));
    expect(await screen.findByText(/Your rework reason is kept/)).toBeInTheDocument();
    expect(screen.getByRole("textbox",{name:"What needs to change?"})).toHaveValue("Retain this correction after the update");
    const removedGraph={...document.graph,nodes:document.graph.nodes.filter((node)=>node.id!=="current")};
    const withoutCurrent={...document,version:9,graph:removedGraph,activeGraph:removedGraph};
    mounted.rerender(view(withoutCurrent));
    const retained=await screen.findByRole("textbox",{name:"What needs to change?"});
    expect(retained).toHaveValue("Retain this correction after the update");
    await waitFor(()=>expect(retained).toHaveAttribute("readonly"));
    expect(screen.queryByRole("button",{name:"Confirm rework"})).not.toBeInTheDocument();
    expect(withoutCurrent.graph.nodes.some((node)=>node.id==="current")).toBe(false);
  } finally {client.clear();}
});

it("honors server node actions during automatic plan synchronization", async () => {
  const { document, wire, client } = nodeAcceptanceFixture();
  client.setQueryData(workflowKeys.execution("ws", document.id), workflowExecutionSchema.parse({ ...wire, nodes: wire.nodes.map((node) => ({ ...node, allowed_actions: [] })) }));
  renderWithI18n(<QueryClientProvider client={client}><WorkflowDialog wsId="ws" document={document} readOnly highlightIssueId="issue-current" nodeActionIssueId="issue-current" onClose={vi.fn()} onSaved={vi.fn()} /></QueryClientProvider>);
  try {
    expect(screen.queryByRole("button", { name: "Accept this round" })).not.toBeInTheDocument();
    await act(async () => client.setQueryData(workflowKeys.execution("ws", document.id), workflowExecutionSchema.parse({ ...wire, plan_changed: true })));
    expect(await screen.findByRole("button", { name: "Accept this round" })).toBeEnabled();
    expect(requests.mock.calls.every(([, options]) => !options?.method || options.method === "GET")).toBe(true);
  } finally { client.clear(); }
});

it("does not let node acceptance bypass unsaved edits in an editable dialog", async () => {
  const { document, client } = nodeAcceptanceFixture();
  renderWithI18n(<QueryClientProvider client={client}><WorkflowDialog wsId="ws" document={document} highlightIssueId="issue-current" nodeActionIssueId="issue-current" onClose={vi.fn()} onSaved={vi.fn()} /></QueryClientProvider>);
  try {
    expect(screen.getByRole("button", { name: "Accept this round" })).toBeEnabled();
    fireEvent.change(screen.getByLabelText(/Title/), { target: { value: "Unsaved plan change" } });
    expect(screen.queryByRole("button", { name: "Accept this round" })).not.toBeInTheDocument();
  } finally { client.clear(); }
});
