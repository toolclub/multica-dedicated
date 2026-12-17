import "../../test/workflow-i18n";
import { useState } from "react";
import { expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { documentSchema, workflowExecutionSchema, useWorkflowDraftStore, type WorkflowGraph } from "@multica/core/seeyon/workflows";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { RESOURCES } from "../../locales";
const requestJSON = vi.hoisted(() => vi.fn());
const summaryRender = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", async () => ({
  ...(await vi.importActual("@multica/core/api")),
  api: {
    requestJSON,
    listMembers: async () => [
      { user_id: "alice", name: "Alice", role: "member" },
    ],
    listAgents: async () => [
      { id: "allowed", owner_id: "alice", runtime_id: "runtime", name: "My agent" },
      { id: "shared", owner_id: "bob", runtime_id: "runtime", runtime_availability: "offline", name: "Shared agent", permission_mode: "public_to", invocation_targets: [{ target_type: "workspace", target_id: "ws" }] },
      { id: "unbound", owner_id: "alice", runtime_id: "", name: "Unbound agent" },
      {
        id: "private",
        owner_id: "bob",
        runtime_id: "runtime",
        permission_mode: "private",
        name: "Private agent",
      },
    ],
    listSquads: async () => [
      { id: "design-squad", leader_id: "allowed", name: "Design squad" },
      { id: "shared-squad", leader_id: "shared", name: "Shared squad" },
      { id: "private-squad", leader_id: "private", name: "Private squad" },
      { id: "unbound-squad", leader_id: "unbound", name: "Unbound squad" },
    ],
    getAssigneeFrequency: async () => [],
  },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/paths", async()=>({...await vi.importActual("@multica/core/paths"),useWorkspacePaths:()=>({issueDetail:(id:string)=>"/ws/issues/"+id})}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: (_type: string, id: string) => id }),
}));
vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: ({ actorType, actorId }: { actorType: string; actorId: string }) => (
    <span data-testid={`actor-avatar-${actorType}-${actorId}`} />
  ),
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (s: (x: unknown) => unknown) => s({ user: { id: "alice" } }),
    { getState: () => ({ user: { id: "alice" } }) },
  ),
}));
vi.mock("./linked-issue-picker", () => ({ LinkedIssuePicker: () => null }));
vi.mock("./linked-issue-summary", () => ({
  LinkedIssueSummary: ({ issueId }: { issueId?: string }) => {summaryRender(issueId); return <span data-testid="linked-issue-summary">{issueId ?? "none"}</span>;},
}));
vi.mock("./workflow-panel-chat", () => ({
  default: ({agentId, target, targetKey}: {agentId: string; target?: string; targetKey?: string}) =>
    <div data-testid="panel-conversation">{agentId} {target} {targetKey}</div>,
}));
import { WorkflowCanvas } from "./workflow-canvas";
import { WorkflowDialog } from "./workflow-dialog";
it("isolates each node's rework draft and restores its scope on return", async () => {
  const graph: WorkflowGraph = {nodes:["a","b"].map((id,index)=>({id,title:id,description:"Deliver",assignee:{type:"member",id:"alice"},position:{x:index*280,y:0},issueId:`issue-${id}`})),edges:[{id:"ab",source:"a",target:"b",kind:"dependency"}]};
  requestJSON.mockResolvedValueOnce({enabled:true,supports_node_only_rework:true});
  const execution=workflowExecutionSchema.parse({state:"active",version:1,plan_hash:"hash",confirmed_by:"alice",nodes:["a","b"].map((id)=>({node_id:id,round:1,issue_id:`issue-${id}`,state:"accepted"}))});
  const client=new QueryClient({defaultOptions:{queries:{retry:false}}});
  render(<QueryClientProvider client={client}><WorkflowCanvas wsId="ws" referenceId="doc" execution={execution} graph={graph} onChange={vi.fn()} /></QueryClientProvider>);
  fireEvent.change(screen.getByRole("combobox",{name:"Node details"}),{target:{value:"a"}});
  fireEvent.click(screen.getByRole("button",{name:"Request rework"}));
  fireEvent.click(await screen.findByRole("radio", {name: "Redo this step only"}));
  fireEvent.change(screen.getByRole("textbox",{name:"What needs to change?"}),{target:{value:"Only node A needs this change"}});
  fireEvent.change(screen.getByRole("combobox",{name:"Node details"}),{target:{value:"b"}});
  expect(screen.queryByRole("textbox",{name:"What needs to change?"})).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button",{name:"Request rework"}));
  expect(screen.getByRole("textbox",{name:"What needs to change?"})).toHaveValue("");
  fireEvent.change(screen.getByRole("combobox", {name: "Node details"}), {target: {value: "a"}});
  expect(screen.getByRole("textbox", {name: "What needs to change?"})).toHaveValue("Only node A needs this change");
  expect(screen.getByRole("radio", {name: "Redo this step only"})).toBeChecked();
  fireEvent.click(screen.getByRole("button", {name: "Cancel"}));
  fireEvent.change(screen.getByRole("combobox", {name: "Node details"}), {target: {value: "b"}});
  fireEvent.change(screen.getByRole("combobox", {name: "Node details"}), {target: {value: "a"}});
  expect(screen.queryByRole("textbox", {name: "What needs to change?"})).toBeNull();
});
function Harness({ issueId, requireAssignee = true, unassigned = false }: { issueId?: string; requireAssignee?: boolean; unassigned?: boolean }) {
  const [graph, setGraph] = useState<WorkflowGraph>({
    nodes: [
      {
        id: "n",
        title: "Review",
        description: "Check",
        assignee: unassigned ? null : { type: "member", id: "alice", name: "Alice" },
        position: { x: 0, y: 0 },
        issueId,
      },
    ],
    edges: [],
  });
  return (
    <div style={{ height: 600 }}>
      <WorkflowCanvas wsId="ws" graph={graph} onChange={setGraph} requireAssignee={requireAssignee} />
    </div>
  );
}
it("shows that a template assignee is chosen after loading instead of marking it required", () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={qc}><Harness requireAssignee={false} unassigned /></QueryClientProvider>);
  expect(screen.getByText("Choose after loading")).toBeInTheDocument();
  expect(screen.queryByText("Required")).not.toBeInTheDocument();
});
it("keeps the required assignee hint for an actual workflow reference", () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={qc}><Harness unassigned /></QueryClientProvider>);
  expect(screen.getByText("Required")).toBeInTheDocument();
  expect(screen.queryByText("Choose after loading")).not.toBeInTheDocument();
});

it("projects member, agent and squad names for ID-only API assignments without changing the graph", async () => {
  const assignments = [
    {type:"member",id:"alice",label:"Alice"},
    {type:"agent",id:"allowed",label:"My agent"},
    {type:"squad",id:"design-squad",label:"Design squad"},
    {type:"member",id:"gone",label:"The selected assignee is unavailable or you cannot invoke it. Choose another assignee."},
  ];
  const graph:WorkflowGraph={nodes:assignments.map((actor,index)=>({id:`display-${index}`,title:`Display ${index}`,description:"Deliver",assignee:{type:actor.type as "member"|"agent"|"squad",id:actor.id},position:{x:index*280,y:0}})),edges:[]};
  const change=vi.fn();
  const qc=new QueryClient({defaultOptions:{queries:{retry:false}}});
  render(<QueryClientProvider client={qc}><WorkflowCanvas wsId="ws" graph={graph} readOnly onChange={change}/></QueryClientProvider>);
  for(const [index,actor] of assignments.entries()){
    const card=screen.getByTestId(`rf__node-display-${index}`);
    expect(await within(card).findByText(actor.label)).toBeInTheDocument();
    expect(within(card).queryByText("Required")).not.toBeInTheDocument();
  }
  expect(change).not.toHaveBeenCalled();
  expect(graph.nodes.every((node)=>node.assignee?.name===undefined)).toBe(true);
});
it("describes acceptance as a delivery gate that members or agents can complete", () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={qc}><Harness /></QueryClientProvider>);
  fireEvent.change(screen.getByRole("combobox", { name: "Node details" }), { target: { value: "n" } });
  const gate = screen.getByRole("checkbox", { name: "Continue after acceptance" });
  fireEvent.click(gate);
  expect(gate).toBeChecked();
  expect(screen.getByText(/A member reviews the delivery/)).toHaveTextContent("delegates acceptance to Mika");
  expect(screen.queryByText("Requires human confirmation")).not.toBeInTheDocument();
});
it("duplicates an assigned node without inheriting its existing Issue", () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={qc}><Harness issueId="original-issue" /></QueryClientProvider>);
  fireEvent.change(screen.getByRole("combobox", { name: "Node details" }), { target: { value: "n" } });
  fireEvent.click(screen.getByRole("button", { name: "Duplicate" }));
  expect(screen.getAllByTestId("linked-issue-summary").filter((item) => item.textContent === "original-issue")).toHaveLength(1);
});
it("opens node details through a keyboard-accessible selector and excludes private agents", async () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={RESOURCES}>
        <Harness />
      </I18nProvider>
    </QueryClientProvider>,
  );
  fireEvent.change(screen.getByRole("combobox", { name: "Node details" }), {
    target: { value: "n" },
  });
  expect(screen.getByLabelText(/Title/)).toHaveValue("Review");
  expect(screen.getAllByTestId("actor-avatar-member-alice").length).toBeGreaterThan(0);
  fireEvent.click(screen.getByRole("button", { name: "Assignee" }));
  const menu = await screen.findByRole("dialog");
  const option = (await within(menu).findByText("My agent")).closest("[data-picker-item]");
  expect(option).toContainElement(
    screen.getByTestId("actor-avatar-agent-allowed"),
  );
  expect(within(menu).getByText("Private agent").closest("[data-picker-item]")).toBeDisabled();
  fireEvent.click(option!);
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  expect(screen.getAllByTestId("actor-avatar-agent-allowed").length).toBeGreaterThan(0);
  fireEvent.change(screen.getByLabelText(/Title/), { target: { value: "" } });
  expect(screen.getByLabelText(/Title/)).toHaveAttribute(
    "aria-invalid",
    "true",
  );
  expect(screen.getByRole("status")).toHaveTextContent("Enter a title");
});

it.each([
  ["design-squad", "Design squad"],
  ["shared-squad", "Shared squad"],
])("keeps selected squad %s in the node and restores it when switching nodes", async (id, name) => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={qc}>
    <I18nProvider locale="en" resources={RESOURCES}><Harness /></I18nProvider>
  </QueryClientProvider>);
  const selector = screen.getByRole("combobox", { name: "Node details" });
  fireEvent.change(selector, { target: { value: "n" } });
  fireEvent.click(screen.getByRole("button", { name: "Assignee" }));
  const menu = await screen.findByRole("dialog");
  fireEvent.click((await within(menu).findByText(name)).closest("[data-picker-item]")!);
  expect(screen.getByRole("button", { name: "Assignee" })).toHaveTextContent(id);
  expect(screen.getAllByTestId(`actor-avatar-squad-${id}`).length).toBeGreaterThan(0);
  fireEvent.click(screen.getByRole("button", { name: "Add node" }));
  fireEvent.change(selector, { target: { value: "n" } });
  expect(screen.getByRole("button", { name: "Assignee" })).toHaveTextContent(id);
});

it("does not silently clear an assignee when a squad leader is not invokable", async () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={qc}>
    <I18nProvider locale="en" resources={RESOURCES}><Harness /></I18nProvider>
  </QueryClientProvider>);
  fireEvent.change(screen.getByRole("combobox", { name: "Node details" }), { target: { value: "n" } });
  fireEvent.click(screen.getByRole("button", { name: "Assignee" }));
  const menu = await screen.findByRole("dialog");
  const option = (await within(menu).findByText("Private squad")).closest("[data-picker-item]");
  expect(option).toBeDisabled();
  expect(within(menu).getByText("Unbound squad").closest("[data-picker-item]")).toBeDisabled();
  fireEvent.click(option!);
  expect(screen.getByRole("button", { name: "Assignee" })).toHaveTextContent("alice");
});

it("starts a new undo checkpoint after replacing local edits with a newer server version", async () => {
  useWorkflowDraftStore.setState({ references: {}, editors: {}, storageFailed: false });
  const wire = { id: "reference", workspace_id: "ws", kind: "reference", name: "Plan", version: 1,
    graph: { nodes: [{ id: "n", title: "Review", description: "Check", assignee: { type: "member", id: "alice" }, position: { x: 0, y: 0 } }], edges: [] },
    created_at: "now", updated_at: "now" };
  requestJSON.mockResolvedValue({ ...wire, version: 3, graph: { ...wire.graph, nodes: [{ ...wire.graph.nodes[0], title: "Remote plan" }] } });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={qc}><WorkflowDialog wsId="ws" document={documentSchema.parse(wire)} onClose={vi.fn()} onSaved={vi.fn()} /></QueryClientProvider>);
  fireEvent.change(screen.getByRole("combobox", { name: "Node details" }), { target: { value: "n" } });
  fireEvent.change(screen.getByLabelText(/Title/), { target: { value: "Local edit" } });
  expect(screen.getByRole("button", { name: /^Undo$/ })).toBeEnabled();
  fireEvent.click(screen.getByRole("button", { name: "Load latest" }));
  const confirm = screen.getByText("Your current edits will be kept in Draft backups before loading the latest version.").closest('[role="alert"]')!;
  fireEvent.click(within(confirm as HTMLElement).getByRole("button", { name: "Load latest" }));
  await screen.findByRole("option", { name: "Remote plan" });
  expect(screen.getByRole("button", { name: /^Undo$/ })).toBeDisabled();
});

it("shares undo across workflow names and node text while preserving native field shortcuts",()=>{
  useWorkflowDraftStore.setState({references:{},editors:{},backups:{},storageFailed:false});
  const doc=documentSchema.parse({id:"key-undo",workspace_id:"ws",kind:"reference",name:"Original",version:1,
    graph:{nodes:[{id:"n",title:"Design",description:"Scope",assignee:null,position:{x:0,y:0}}],edges:[]},created_at:"now",updated_at:"now"});
  const client=new QueryClient({defaultOptions:{queries:{retry:false}}});
  const view=render(<QueryClientProvider client={client}><WorkflowDialog wsId="ws" document={doc} onClose={vi.fn()} onSaved={vi.fn()}/></QueryClientProvider>);
  try{
    fireEvent.change(screen.getByLabelText("Workflow name"),{target:{value:"Edited name"}});
    fireEvent.change(screen.getByRole("combobox",{name:"Node details"}),{target:{value:"n"}});
    const title=screen.getByLabelText(/Title/);
    const description=screen.getByLabelText(/Description/);
    fireEvent.change(title,{target:{value:"First letter"}});
    fireEvent.change(title,{target:{value:"Complete title"}});
    fireEvent.change(description,{target:{value:"New scope"}});
    expect(fireEvent.keyDown(description,{key:"z",ctrlKey:true})).toBe(true);
    expect(title).toHaveValue("Complete title");expect(description).toHaveValue("New scope");
    const toolbar=screen.getByRole("button",{name:"Undo"});
    expect(fireEvent.keyDown(toolbar,{key:"z",metaKey:true})).toBe(false);
    expect(description).toHaveValue("Scope");expect(title).toHaveValue("Complete title");
    fireEvent.click(toolbar);
    expect(title).toHaveValue("Design");
    fireEvent.keyDown(toolbar,{key:"z",ctrlKey:true});
    expect(screen.getByLabelText("Workflow name")).toHaveValue("Original");
    fireEvent.keyDown(toolbar,{key:"y",ctrlKey:true});
    fireEvent.keyDown(toolbar,{key:"Z",metaKey:true,shiftKey:true});
    expect(screen.getByLabelText("Workflow name")).toHaveValue("Edited name");
    expect(title).toHaveValue("Complete title");
    fireEvent.click(screen.getByRole("button",{name:"Add node"}));
    expect(screen.getByRole("button",{name:"Redo"})).toBeDisabled();
    expect(screen.getAllByTestId(/^rf__node-/)).toHaveLength(2);
    fireEvent.click(toolbar);
    expect(screen.getAllByTestId(/^rf__node-/)).toHaveLength(1);
  } finally{view.unmount();client.clear();}
});

it("editing one of 200 nodes does not rerender unrelated node summaries", () => {
  const initial:WorkflowGraph={nodes:Array.from({length:200},(_,index)=>({id:`node-${index}`,title:`Node ${index}`,description:"Deliver",assignee:{type:"member",id:"alice"},position:{x:index*280,y:0},issueId:`issue-${index}`})),edges:[]};
  function LargeCanvas() {const [graph,setGraph]=useState(initial);return <WorkflowCanvas wsId="ws" graph={graph} onChange={setGraph} />;}
  const client=new QueryClient({defaultOptions:{queries:{retry:false}}});
  render(<QueryClientProvider client={client}><LargeCanvas /></QueryClientProvider>);
  fireEvent.change(screen.getByRole("combobox",{name:"Node details"}),{target:{value:"node-0"}});
  summaryRender.mockClear();
  fireEvent.change(screen.getByRole("textbox",{name:/Title/}),{target:{value:"Updated node"}});
  expect(summaryRender).toHaveBeenCalled();
  expect(summaryRender.mock.calls.every(([id])=>id === "issue-0")).toBe(true);
});

it("undoes and redoes connections, auto layout, and deleting a node together with its incident edge",()=>{
  useWorkflowDraftStore.setState({references:{},editors:{},backups:{},storageFailed:false});
  const graph={nodes:["a","b"].map((id,i)=>({id,title:id,description:id,assignee:null,position:{x:40+i*30,y:22}})),edges:[]};
  const doc=documentSchema.parse({id:"undo-structure",kind:"reference",name:"Graph",workspace_id:"ws",version:1,graph,created_at:"now",updated_at:"now"});
  const drafts=vi.fn();
  const client=new QueryClient({defaultOptions:{queries:{retry:false}}});
  const view=render(<QueryClientProvider client={client}><WorkflowDialog wsId="ws" document={doc} onClose={vi.fn()} onSaved={vi.fn()} onDraftChange={drafts}/></QueryClientProvider>);
  const current=()=>drafts.mock.calls.at(-1)![0].graph as WorkflowGraph;
  const click=(name:string)=>fireEvent.click(screen.getByRole("button",{name}));
  try{
    fireEvent.change(screen.getByRole("combobox",{name:"From"}),{target:{value:"a"}});
    fireEvent.change(screen.getByRole("combobox",{name:"To"}),{target:{value:"b"}});
    click("Add connection");
    const joined=current();
    expect(joined.edges).toHaveLength(1);
    click("Undo");expect(current().edges).toHaveLength(0);
    click("Redo");expect(current()).toEqual(joined);
    click("Auto layout"); const arranged=current();
    expect(arranged.nodes.map(n=>n.position)).not.toEqual(joined.nodes.map(n=>n.position));
    click("Undo");expect(current()).toEqual(joined);
    click("Redo");expect(current()).toEqual(arranged);
    fireEvent.change(screen.getByRole("combobox",{name:"Node details"}),{target:{value:"a"}});
    click("Delete");expect(current().nodes).toHaveLength(1);expect(current().edges).toHaveLength(0);
    click("Undo");expect(current()).toEqual(arranged);
    click("Redo");expect(current().nodes).toHaveLength(1);expect(current().edges).toHaveLength(0);
  } finally {view.unmount();client.clear();}
});

const panelGraph = {
  nodes: [{id:"review", title:"Directory review", description:"Review department filters", assignee:null, position:{x:0,y:0}}],
  edges: [],
};
const panelDocument = documentSchema.parse({
  id:"doc", workspace_id:"ws", issue_id:"parent", kind:"reference", version:2, name:"Directory",
  active_revision:2, active_graph:panelGraph, graph:panelGraph, created_at:"now", updated_at:"now",
});
const panelMika = {id:"coordinator", system_key:"mika", name:"Planner", owner_id:"alice", runtime_id:"pi"};

function panelClient(agents: unknown[]) {
  const client = new QueryClient({defaultOptions:{queries:{retry:false,staleTime:Infinity}}});
  client.setQueryData(workspaceKeys.agents("ws"), agents);
  client.setQueryData(workspaceKeys.members("ws"), [{user_id:"alice", name:"Alice", role:"member"}]);
  return client;
}

it("edits the current selection manually until a callable Mika is available", async () => {
  const client = panelClient([]);
  const edit = vi.fn();
  const view = render(<QueryClientProvider client={client}>
    <WorkflowCanvas wsId="ws" graph={panelDocument.graph} progressView readOnly onChange={vi.fn()} onEdit={edit}/>
  </QueryClientProvider>);
  try {
    fireEvent.change(screen.getByRole("combobox",{name:"Node details"}),{target:{value:"review"}});
    for (const agents of [[], [{...panelMika, system_key:null, name:"Mika"}], [{...panelMika, archived_at:"2026-01-01"}],
      [{...panelMika,runtime_id:""}], [{...panelMika,owner_id:"other",permission_mode:"private"}]]) {
      act(() => {client.setQueryData(workspaceKeys.agents("ws"), agents);});
      expect(screen.queryByRole("button",{name:"Edit with Mika"})).toBeNull();
      expect(screen.getByRole("button",{name:"Edit manually"})).toBeEnabled();
    }
    fireEvent.click(screen.getByRole("button",{name:"Edit manually"}));
    expect(edit).toHaveBeenCalledWith(expect.objectContaining({nodeId:"review"}));
    act(() => {client.setQueryData(workspaceKeys.agents("ws"), [panelMika]);});
    expect(await screen.findByRole("button",{name:"Edit with Mika"})).toBeEnabled();
  } finally {view.unmount();client.clear();}
});

it("keeps the editor usable when Mika is configured or removed while the panel is open", async () => {
  const client = panelClient([]);
  const view = render(<QueryClientProvider client={client}>
    <WorkflowCanvas wsId="ws" graph={panelDocument.graph} panel={panelDocument}
      initialFocus={{nodeId:"review"}} onChange={vi.fn()}/>
  </QueryClientProvider>);
  try {
    expect(screen.queryByRole("button",{name:"Mika"})).toBeNull();
    expect(screen.getByRole("textbox", {name:/^Title/})).toBeVisible();
    expect(screen.getByRole("textbox", {name:/^Title/})).toHaveValue("Directory review");
    expect(screen.queryByTestId("panel-conversation")).toBeNull();
    act(() => {client.setQueryData(workspaceKeys.agents("ws"), [panelMika]);});
    expect(screen.getByRole("textbox", {name:/^Title/})).toBeVisible();
    fireEvent.click(await screen.findByRole("button",{name:"Mika"}));
    expect(await screen.findByTestId("panel-conversation")).toHaveTextContent("coordinator");
    act(() => {client.setQueryData(workspaceKeys.agents("ws"), []);});
    expect(await screen.findByRole("textbox", {name:/^Title/})).toBeVisible();
    expect(screen.queryByTestId("panel-conversation")).toBeNull();
    expect(screen.queryByRole("button",{name:"Mika"})).toBeNull();
  } finally {view.unmount();client.clear();}
});

it("opens template assistance on the current canvas, including a new unsaved step, without requiring an instance", async () => {
  const client = panelClient([panelMika]);
  const ensureTemplate = vi.fn();
  const templatePanel = { workspaceId: "ws", ensureTemplate };
  const view = render(<QueryClientProvider client={client}>
    <WorkflowCanvas wsId="ws" graph={panelGraph} templatePanel={templatePanel} onChange={vi.fn()} />
  </QueryClientProvider>);
  try {
    const chat = await screen.findByTestId("panel-conversation");
    expect(chat).toBeVisible();
    expect(ensureTemplate).not.toHaveBeenCalled();
    fireEvent.change(screen.getByRole("combobox", {name:"Node details"}), { target: { value:"review" } });
    expect(chat).toHaveTextContent("Directory review node:review");
    fireEvent.click(screen.getByRole("button", {name:"Edit manually"}));
    expect(screen.getByRole("textbox", {name:/^Title/})).toHaveValue("Directory review");
    const draft = { ...panelGraph, nodes: panelGraph.nodes.map(node => ({...node, title:"Draft review"})) };
    view.rerender(<QueryClientProvider client={client}>
      <WorkflowCanvas wsId="ws" graph={draft} panel={{ ...panelDocument, kind:"template" }}
        templatePanel={templatePanel} localEdits onChange={vi.fn()} />
    </QueryClientProvider>);
    fireEvent.click(screen.getByRole("button", {name:"Mika"}));
    expect(chat).toBeVisible();
    expect(chat).toHaveTextContent("Draft review node:review");
    expect(ensureTemplate).not.toHaveBeenCalled();
  } finally {view.unmount();client.clear();}
});
