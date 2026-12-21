import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { documentSchema, graphSchema, workflowExecutionSchema, workflowKeys } from "@multica/core/seeyon/workflows";
import { renderWithI18n } from "../../test/i18n";
import { IssueExecutionMap } from "./issue-execution-map";
import { ReviewInbox } from "./review-inbox";
import { ChatWorkflowDecisions } from "./chat-workflow-decisions";

const api = vi.hoisted(() => ({
  requestJSON: vi.fn(), updateIssue: vi.fn(), getIssue: vi.fn(), listAttachments: vi.fn(), listIssuePullRequests: vi.fn(),
  listTimeline: vi.fn(), createComment: vi.fn(),
  listMembers: async () => [{user_id:"mei",name:"Mei",role:"member"}], listAgents:async()=>[], listSquads:async()=>[],
  listIssueStatuses:async()=>({statuses:[]}),
}));
vi.mock("@multica/core/api", async () => ({...(await vi.importActual("@multica/core/api")),api}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/auth", () => ({ useAuthStore: (selector:(value:unknown)=>unknown) => selector({user:{id:"member"}}) }));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("@multica/core/paths", async () => ({ ...await vi.importActual("@multica/core/paths"),  useWorkspacePaths: () => ({inbox:()=>"/inbox",issueDetail:(id:string)=>"/issues/"+id}) }));
vi.mock("../../navigation", () => ({ AppLink: ({href,children}:{href:string;children:ReactNode}) => <a href={href}>{children}</a> }));
vi.mock("../../issues/components/deliverables/use-open-attachment", () => ({ useOpenAttachment: () => ({open:vi.fn(),modal:null}) }));
vi.mock("@multica/core/realtime", async () => ({ ...(await vi.importActual("@multica/core/realtime")), useWSEvent:()=>{}, useWSReconnect:()=>{} }));
vi.mock("../../issues/components/comment-input", ()=>({
  CommentInput: ({onSubmit,draftKey}:{onSubmit:(body:string)=>Promise<unknown>;draftKey:string}) =>
    <button data-testid={draftKey} onClick={()=>{void onSubmit("Include all nested departments");}}>Send node comment</button>,
}));

const definitions = [
  ["web","Frontend MR review"], ["api","Backend MR review"], ["deploy","Deploy directory search"],
];
const graph = graphSchema.parse({
  nodes: definitions.map(([id,title],index)=>({id,title,description:title,assignee:{type:"member",id:"mei"},position:{x:index*320,y:0}})),
  edges:["web","api"].map(id=>({id:id+"-deploy",source:id,target:"deploy",kind:"dependency"})),
});
function wire(states: string[]) {
  return {state:"active",version:5,plan_hash:"hash",
    nodes:definitions.map(([id],i)=>({node_id:id,issue_id:"issue-"+id,state:states[i],round:2,dispatch_epoch:4,
      reason:states[i]==="waiting"?"workflow_waiting_for_predecessor":"",allowed_actions:states[i]==="review"?["accept","rework"]:[]})),
    issue_facts:definitions.map(([id,title])=>({id:"issue-"+id,identifier:"DIR-"+id,title,status:"in_review",revision:7})),
  };
}
function mount() {
  const client = new QueryClient({defaultOptions:{queries:{retry:false,staleTime:Infinity}}});
  const view = renderWithI18n(<QueryClientProvider client={client}><IssueExecutionMap
    wsId="ws" referenceId="directory" graph={graph} stale={false} allowConfirm/></QueryClientProvider>);
  return {client,view};
}
beforeEach(() => { vi.clearAllMocks(); });

it("locates the two current reviewers without treating the waiting join as active", async()=>{
  api.requestJSON.mockImplementation(async(path:string)=>path.endsWith("/config")?{enabled:true}:wire(["review","review","waiting"]));
  const {client,view}=mount();
  try {
    const steps=await screen.findByTestId("workflow-current-steps");
    const backend=await within(steps).findByRole("button",{name:/Backend MR review.*Mei/});
    expect(within(steps).getByRole("button",{name:/Frontend MR review.*Mei/})).toBeVisible();
    expect(within(steps).queryByText("Deploy directory search")).not.toBeInTheDocument();
    fireEvent.click(backend);
    expect(backend).toHaveAttribute("aria-pressed","true");
    expect(screen.getAllByRole("button",{name:"Accept this round"})).toHaveLength(2);
  } finally {view.unmount();client.clear();}
});

it("syncs the parent review against both plan versions without losing the open draft", async () => {
  const client = new QueryClient({defaultOptions:{queries:{retry:false,staleTime:Infinity}}});
  const state = wire(["review","accepted","waiting"]);
  const refresh = vi.fn();
  api.requestJSON.mockImplementation(async (path:string) => path.endsWith("/config")
    ? {enabled:true,supports_node_only_rework:true} : state);
  const renderMap = (hash:string) => <QueryClientProvider client={client}><IssueExecutionMap
    wsId="ws" referenceId="directory" graph={graph} graphHash={hash}
    onRefreshGraph={refresh} stale={false} allowConfirm/></QueryClientProvider>;
  const view = renderWithI18n(renderMap("hash"));
  try {
    fireEvent.click(await screen.findByRole("button",{name:"Request rework"}));
    fireEvent.click(await screen.findByRole("radio",{name:"Redo this step only"}));
    fireEvent.change(screen.getByRole("textbox"), {target:{value:"Check inactive departments"}});
    view.rerender(renderMap("changed"));
    expect(await screen.findByText(/Updating review details/)).toBeVisible();
    await waitFor(() => expect(refresh).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(api.requestJSON.mock.calls.filter(([path])=>path.endsWith("/execution"))).toHaveLength(2));
    expect(screen.queryByRole("button", {name:"Confirm rework"})).toBeNull();
    act(() => client.setQueryData(workflowKeys.execution("ws","directory"), workflowExecutionSchema.parse({...state,plan_hash:"changed"})));
    expect(await screen.findByDisplayValue("Check inactive departments")).toBeVisible();
    expect(screen.getByRole("radio",{name:"Redo this step only"})).toBeChecked();
  } finally {view.unmount();client.clear();}
});

it("prioritises decisions ahead of the graph and keeps an in-progress reason when switching between parallel cards",async()=>{
  api.requestJSON.mockImplementation(async(path:string)=>path.endsWith("/config")?{enabled:true}:wire(["review","review","review"]));
  const {client,view}=mount();
  try {
    const all=await screen.findAllByTestId("workflow-decision-card");
    const second=all.find(card=>card.dataset.nodeId==="api")!;
    expect(second.compareDocumentPosition(screen.getByTestId("workflow-canvas")) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    fireEvent.click(within(second).getByRole("button",{name:"Request rework"}));
    expect(within(second).queryByRole("radio",{name:"Redo this step only"})).toBeNull();
    const draft=within(second).getByRole("textbox",{name:"What needs to change?"});
    fireEvent.change(draft,{target:{value:"Keep nested-department access isolated"}});
    const steps=screen.getByTestId("workflow-current-steps");
    fireEvent.change(within(steps).getByRole("combobox",{name:"Other current steps"}),{target:{value:"deploy"}});
    expect(second).toHaveAttribute("hidden");
    expect(second).toContainElement(draft);
    fireEvent.click(within(steps).getByRole("button",{name:/Backend MR review/}));
    expect(second).not.toHaveAttribute("hidden");
    expect(draft).toHaveValue("Keep nested-department access isolated");
    expect(api.requestJSON.mock.calls.some(([path])=>path.endsWith("/execution/rework"))).toBe(false);
  } finally {view.unmount();client.clear();}
});

it("keeps the rework receipt on its original card across queuing, dispatch, refresh and delivery",async()=>{
  const message="Show the selected department scope";
  const snapshot=(phase:"review"|"queued"|"working"|"delivered")=>{
    const base=wire(["review","accepted","waiting"]);
    return {...base,nodes:base.nodes.map(n=>n.node_id!=="web"?
      {...n,rework_requests:phase==="working"?[message]:[]}:
      {...n,state:phase==="working"?"running":"review",round:phase==="working"||phase==="delivered"?3:2,
        pending_rework_requests:phase==="queued"?[message]:undefined,
        rework_pending_delivery:phase==="working",rework_requests:phase==="working"||phase==="delivered"?[message]:[],
        run_status:phase==="working"?"running":undefined,allowed_actions:phase==="queued"||phase==="working"?["rework"]:["accept","rework"]})};
  };
  let phase:"review"|"queued"|"working"|"delivered"="review";
  let resolve!:()=>void;
  const block=new Promise<void>(done=>{resolve=done;});
  api.requestJSON.mockImplementation(async(path:string)=>{
    if(path.endsWith("/config"))return {enabled:true,supports_node_only_rework:true};
    if(path.endsWith("/rework")){await block;phase="queued";}
    return snapshot(phase);
  });
  const a=mount();
  try {
    const panel=await screen.findByTestId("workflow-decision-card");
    fireEvent.click(within(panel).getByRole("button",{name:"Request rework"}));
    fireEvent.change(within(panel).getByRole("textbox",{name:"What needs to change?"}),{target:{value:message}});
    const submit=within(panel).getByRole("button",{name:"Confirm rework"});
    fireEvent.click(submit);
    fireEvent.click(submit);
    await act(async()=>{resolve();await block;});
    expect(await within(panel).findByText("Rework received. Preparing the new round.")).toBeVisible();
    expect(api.requestJSON.mock.calls.filter(([url])=>url.endsWith("/execution/rework"))).toHaveLength(1);
    fireEvent.click(within(panel).getByRole("button",{name:"Add a rework requirement"}));
    expect(within(panel).queryByRole("radio",{name:"Redo this step only"})).toBeNull();
    fireEvent.change(within(panel).getByRole("textbox",{name:"What needs to change?"}),{target:{value:message}});
    expect(within(panel).getByRole("button",{name:"Save requirement"})).toBeDisabled();
    fireEvent.change(within(panel).getByRole("textbox",{name:"What needs to change?"}),{target:{value:"Keep the original department filter"}});
    expect(within(panel).getByRole("button",{name:"Save requirement"})).toBeEnabled();
    phase="working";
    await act(async()=>{await a.client.invalidateQueries({queryKey:workflowKeys.execution("ws","directory")});});
    expect(await within(panel).findByText("The runtime has started this rework round.")).toBeVisible();
    expect(screen.getAllByTestId("workflow-decision-card")).toHaveLength(1);
  } finally {a.view.unmount();a.client.clear();}
  const b=mount();
  try {
    const panel=await screen.findByTestId("workflow-decision-card");
    expect(within(panel).getByTestId("workflow-rework-feedback")).toHaveTextContent("The runtime has started");
    phase="delivered";
    await act(async()=>{await b.client.invalidateQueries({queryKey:workflowKeys.execution("ws","directory")});});
    expect(await within(panel).findByText("This round is ready for review. Check the delivery against the rework request.")).toBeVisible();
    expect(within(panel).getByRole("button",{name:"Accept this round"})).toBeEnabled();
  } finally {b.view.unmount();b.client.clear();}
});

it("shows concurrent review cards without opening a node and removes settled decisions on refresh", async()=>{
  let status=wire(["review","running","waiting"]);
  api.requestJSON.mockImplementation(async(path:string)=>path.endsWith("/config")?{enabled:true}:status);
  const {client,view}=mount();
  try {
    const first=await screen.findByTestId("workflow-decision-card");
    expect(first).toHaveAttribute("data-node-id","web");
    expect(within(first).getByRole("button",{name:"Accept this round"})).toBeEnabled();
    expect(first).toHaveTextContent("Waiting for Backend MR review");
    const brief=within(first).getByTestId("workflow-decision-brief");
    const actions=within(first).getByTestId("workflow-decision-actions");
    expect(brief).toHaveTextContent("Waiting for Backend MR review");
    expect(brief).toHaveClass("max-h-[320px]","overflow-y-auto");
    expect(actions).toHaveClass("justify-end","flex-wrap");
    expect(brief.contains(actions)).toBe(false);
    expect(brief.compareDocumentPosition(actions) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(within(actions).getAllByRole("button").at(-1)).toHaveAccessibleName("Accept this round");
    expect(await screen.findAllByTestId(/^rf__node-/)).toHaveLength(3);
    status=wire(["review","review","waiting"]);
    await act(async()=>{await client.invalidateQueries({queryKey:workflowKeys.execution("ws","directory")});});
    await waitFor(()=>expect(screen.getAllByTestId("workflow-decision-card")).toHaveLength(2));
    fireEvent.click(screen.getByTestId("rf__node-api"));
    expect(screen.getAllByRole("button",{name:"Accept this round"})).toHaveLength(2);
    status=wire(["review","accepted","waiting"]);
    await act(async()=>{await client.invalidateQueries({queryKey:workflowKeys.execution("ws","directory")});});
    await waitFor(()=>expect(screen.getAllByRole("button",{name:"Accept this round"})).toHaveLength(1));
    expect(screen.getByTestId("rf__node-api")).toHaveTextContent("Accepted");
    expect(api.getIssue).not.toHaveBeenCalled();
    expect(api.listAttachments).not.toHaveBeenCalled();
  } finally { view.unmount(); client.clear(); }
  const fresh=mount();
  try {expect(await screen.findByTestId("workflow-decision-card")).toHaveAttribute("data-node-id","web");}
  finally {fresh.view.unmount();fresh.client.clear();}
});

it("submits explicitly selected issue evidence with the acceptance and round identity",async()=>{
  const status=wire(["accepted","review","waiting"]);
  api.requestJSON.mockImplementation(async(path:string)=>path.endsWith("/config")?{enabled:true,supports_status_intent:true}:status);
  api.listAttachments.mockResolvedValue([{id:"report",filename:"directory-tests.md"}]);
  api.listIssuePullRequests.mockResolvedValue({pull_requests:[{id:"mr",html_url:"https://example.test/mr/8",number:8,repo_name:"backend",title:"Directory filter",head_sha:"12345678abcd"}]});
  const {client,view}=mount();
  try {
    const card=await screen.findByTestId("workflow-decision-card");
    fireEvent.click(await within(card).findByText("Choose acceptance evidence (optional)"));
    fireEvent.click(await within(card).findByRole("checkbox",{name:"directory-tests.md"}));
    fireEvent.click(within(card).getByRole("checkbox",{name:"Directory filter"}));
    expect(within(card).getByText("Checks unavailable")).toBeVisible();
    fireEvent.change(within(card).getByRole("textbox",{name:"Review conclusion"}),{target:{value:"Verified department subtree scope"}});
    fireEvent.click(within(card).getByRole("button",{name:"Accept this round"}));
    await waitFor(()=>expect(api.requestJSON.mock.calls.some(([url])=>url.endsWith("/execution/accept"))).toBe(true));
    const [,input]=api.requestJSON.mock.calls.find(([url])=>url.endsWith("/execution/accept"))!;
    expect(JSON.parse(input.body)).toMatchObject({node_id:"api",round:2,dispatch_epoch:4,issue_revision:7,acceptance_evidence:{
      note:"Verified department subtree scope",attachments:[{id:"report"}],merge_requests:[{url:"https://example.test/mr/8",head_sha:"12345678abcd"}],
    }});
  } finally {view.unmount();client.clear();}
});

it("explains an unreleased dependency and only offers deferred advancement when the server allows it",async()=>{
  const base=wire(["released","waiting","waiting"]);
  const released={...base.nodes[0],dependency_accepted:false};
  const held={...base.nodes[1],status_disposition:"deferred",allowed_actions:[] as string[]};
  let data={...base,nodes:[released,held,base.nodes[2]]};
  api.requestJSON.mockImplementation(async(path:string)=>path.endsWith("/config")?{enabled:true,supports_status_intent:true}:data);
  const {view,client}=mount();
  try {
    const deploy=await screen.findByTestId("rf__node-deploy");
    await waitFor(()=>expect(deploy).toHaveTextContent("Waiting for prerequisites"));
    fireEvent.click(deploy);
    expect(within(screen.getByRole("region",{name:"Deploy directory search"})).getByText(/Frontend MR review/)).toBeVisible();
    expect(screen.queryByRole("button",{name:"Accept and continue"})).toBeNull();
    data={...data,nodes:[released,{...held,allowed_actions:["advance"]},base.nodes[2]]};
    await act(async()=>{await client.invalidateQueries({queryKey:workflowKeys.execution("ws","directory")});});
    expect(await screen.findByRole("button",{name:"Accept and continue"})).toBeEnabled();
  } finally {view.unmount();client.clear();}
});

it("only shows actionable decisions for the original bound chat while keeping other parallel decisions accessible",async()=>{
  const doc=documentSchema.parse({id:"directory",workspace_id:"ws",issue_id:"parent",chat_session_id:"original",
    active_revision:2,version:2,kind:"reference",name:"Directory",graph,active_graph:graph,created_at:"now",updated_at:"now"});
  const client = new QueryClient({defaultOptions:{queries:{retry:false}}});
  api.requestJSON.mockResolvedValue({enabled:true});
  function chat(sessionId:string,states:string[]) {
    return <QueryClientProvider client={client}><ChatWorkflowDecisions sessionId={sessionId} wsId="ws" document={doc}
      execution={workflowExecutionSchema.parse(wire(states))} stale={false} onRetry={()=>{}}/></QueryClientProvider>;
  }
  const view=renderWithI18n(chat("other",["review","review","waiting"]));
  try {
    expect(screen.queryByTestId("chat-workflow-decisions")).not.toBeInTheDocument();
    view.rerender(chat("original",["review","review","waiting"]));
    expect(screen.getAllByRole("button",{name:"Accept this round"})).toHaveLength(1);
    fireEvent.click(screen.getByRole("button",{name:"Backend MR review"}));
    expect(screen.getByRole("region",{name:"Backend MR review"})).toBeVisible();
    expect(screen.getAllByRole("button",{name:"Accept this round"})).toHaveLength(1);
    view.rerender(chat("original",["accepted","accepted","ready"]));
    expect(screen.queryByRole("button",{name:"Accept this round"})).not.toBeInTheDocument();
    expect(screen.getByRole("link",{name:/Deploy directory search/})).toHaveAttribute("href","/issues/issue-deploy");
  } finally {view.unmount();client.clear();}
});

it("distinguishes an ended primary run from unsettled contributors and legacy unknown counts",async()=>{
  const original=wire(["running","running","waiting"]);
  const base={...original,nodes:original.nodes.map((node,i)=>i===0?{...node,reason:"workflow_waiting_for_issue_update",run_status:"completed"}:node)};
  const data=(unsettled?:number,supplemental?:number)=>({...base,issue_facts:base.issue_facts.map((f,i)=>i===0?{...f,unsettled_runs:unsettled,supplemental_runs:supplemental}:f)});
  let snapshot=data(2,1);
  api.requestJSON.mockImplementation(async(path:string)=>path.endsWith("/config")?{enabled:true}:snapshot);
  const {view,client}=mount();
  try {
    const card=await screen.findByTestId("rf__node-web");
    expect(await within(card).findByText("Waiting for contributor runs to settle")).toBeInTheDocument();
    snapshot=data();
    await act(async()=>{await client.invalidateQueries({queryKey:workflowKeys.execution("ws","directory")});});
    expect(await within(card).findByText("Primary run finished")).toBeInTheDocument();
    snapshot=data(1,1);
    await act(async()=>{await client.invalidateQueries({queryKey:workflowKeys.execution("ws","directory")});});
    expect(await within(card).findByText("Awaiting delivery update")).toBeInTheDocument();
  } finally {view.unmount();client.clear();}
});

it("includes the referenced file and its location in the real rework command",async()=>{
  const snapshot=wire(["review","accepted","waiting"]);
  api.requestJSON.mockImplementation(async(path:string)=>path.endsWith("/config")?{enabled:true}:snapshot);
  api.listAttachments.mockResolvedValue([{id:"report",filename:"permissions.md",markdown_url:"https://example.test/attachments/report.md",content_type:"text/markdown"}]);
  api.listIssuePullRequests.mockResolvedValue({pull_requests:[]});
  const {view,client}=mount();
  try {
    const card=await screen.findByTestId("workflow-decision-card");
    fireEvent.click(within(card).getByRole("button",{name:"Request rework"}));
    fireEvent.click(within(card).getByText("Reference a task file or pull request"));
    fireEvent.change(await within(card).findByRole("textbox",{name:"Version, location or quotation (optional)"}),{target:{value:"v2, line 27: nested departments"}});
    fireEvent.click(await within(card).findByRole("button",{name:"Reference permissions.md"}));
    fireEvent.click(within(card).getByRole("button",{name:"Confirm rework"}));
    await waitFor(()=>expect(api.requestJSON.mock.calls.some(([url])=>url.endsWith("/execution/rework"))).toBe(true));
    const [,input]=api.requestJSON.mock.calls.find(([url])=>url.endsWith("/execution/rework"))!;
    expect(JSON.parse(input.body)).toMatchObject({node_id:"web",round:2,reason:"[permissions.md](<https://example.test/attachments/report.md>)\n> v2, line 27: nested departments"});
  } finally {view.unmount();client.clear();}
});

it("waits for committed comment facts before accepting once and locates the persisted clarification on reopening",async()=>{
  const snapshot=wire(["review","accepted","waiting"]);
  let saved=false;
  const comment={id:"note-id",author_type:"member",author_id:"member",content:"Include all nested departments",type:"comment",created_at:"2026-12-05T00:00:00Z"};
  let release!:()=>void;
  const holdRead=new Promise<void>(resolve=>{release=resolve;});
  const latest={...snapshot,issue_facts:snapshot.issue_facts.map(f=>f.id==="issue-web"?{...f,revision:f.revision+1}:f)};
  api.requestJSON.mockImplementation(async(path:string)=>{
    if (path.endsWith("/config")) return {enabled:true,supports_status_intent:true};
    if (!saved) return snapshot;
    await holdRead;
    return latest;
  });
  api.listAttachments.mockResolvedValue([]);
  api.listIssuePullRequests.mockResolvedValue({pull_requests:[]});
  api.listTimeline.mockImplementation(async()=>saved?[{...comment,type:"comment",actor_type:"member",actor_id:"member"}]:[]);
  api.createComment.mockImplementation(async()=>{saved=true;return comment;});
  const {view,client}=mount();
  try {
    const card=await screen.findByTestId("workflow-decision-card");
    fireEvent.click(await within(card).findByText("Choose acceptance evidence (optional)"));
    fireEvent.change(await within(card).findByRole("textbox",{name:"Review conclusion"}),{target:{value:"Check departments"}});
    fireEvent.click(within(card).getByRole("button",{name:"Add clarification"}));
    fireEvent.click(await within(card).findByTestId("new:issue-web:workflow:web:2"));
    expect(await within(card).findByRole("link",{name:"Include all nested departments"})).toHaveAttribute("href","/issues/issue-web#comment-note-id");
    expect(api.createComment).toHaveBeenCalledExactlyOnceWith(
      "issue-web", comment.content, undefined, undefined, undefined, undefined, undefined, expect.stringMatching(/\S/),
    );
    const accept=within(card).getByRole("button",{name:"Accept this round"});
    expect(accept).toBeDisabled();
    expect(api.requestJSON.mock.calls.some(([path,req])=>req?.method==="POST" && path.includes("/execution/"))).toBe(false);
    await act(async()=>{release();await holdRead;});
    await waitFor(()=>expect(accept).toBeEnabled());
    fireEvent.click(accept);
    await waitFor(()=>expect(api.requestJSON.mock.calls.filter(([path])=>path.endsWith("/execution/accept"))).toHaveLength(1));
    const input=api.requestJSON.mock.calls.find(([path])=>path.endsWith("/execution/accept"))?.[1];
    expect(JSON.parse(input.body)).toMatchObject({node_id:"web",round:2,dispatch_epoch:4,issue_revision:8});
  } finally {view.unmount();client.clear();}
  const fresh=mount();
  try {
    const card=await screen.findByTestId("workflow-decision-card");
    fireEvent.click(within(card).getByRole("button",{name:"Add clarification"}));
    expect(await within(card).findByRole("link",{name:comment.content})).toHaveAttribute("href","/issues/issue-web#comment-note-id");
  } finally {fresh.view.unmount();fresh.client.clear();}
});

it("does not advance a replacement round when a rework wins during a comment send",async()=>{
  const previous=wire(["review","accepted","waiting"]);
  const next=wire(["running","accepted","waiting"]);
  next.nodes[0]!.round=3;
  next.nodes[0]!.dispatch_epoch=5;
  let saved=false;
  api.requestJSON.mockImplementation(async(path:string)=>path.endsWith("/config")?{enabled:true}:saved?next:previous);
  api.listTimeline.mockResolvedValue([]);
  api.createComment.mockImplementation(async()=>{
    saved=true;
    return {id:"note",content:"Update",type:"comment",author_type:"member",author_id:"member",created_at:"2026-12-05T00:00:00Z"};
  });
  const {view,client}=mount();
  try {
    const card=await screen.findByTestId("workflow-decision-card");
    fireEvent.click(within(card).getByRole("button",{name:"Add clarification"}));
    fireEvent.click(await within(card).findByTestId("new:issue-web:workflow:web:2"));
    await waitFor(()=>expect(screen.queryByTestId("workflow-decision-card")).not.toBeInTheDocument());
    expect(screen.getByTestId("rf__node-web")).toHaveTextContent("Round 3");
    expect(api.requestJSON.mock.calls.some(([path])=>path.endsWith("/execution/accept"))).toBe(false);
    expect(api.createComment).toHaveBeenCalledTimes(1);
  } finally {view.unmount();client.clear();}
});

it("prioritises a review over live rework and keeps an unsent draft separate from a new round",async()=>{
  let stage:"editing"|"accepted"|"replaced"="editing";
  api.requestJSON.mockImplementation(async(path:string)=>{
    if(path.endsWith("/config"))return {enabled:true};
    const data=wire([stage==="editing"?"running":"accepted","review","waiting"]);
    return {...data,nodes:data.nodes.map(n=>n.node_id==="web"?{
      ...n, state:stage==="replaced"?"running":n.state, round:stage==="replaced"?3:2,
      dispatch_epoch:stage==="editing"?4:5, allowed_actions:["rework"],
      rework_pending_delivery:stage!=="accepted",rework_requests:["Please revise"],
    }:n)};
  });
  const {client,view}=mount();
  try {
    const cards=await screen.findAllByTestId("workflow-decision-card");
    expect(cards[0]).toHaveAttribute("data-node-id","api");
    expect(screen.getByTestId("workflow-join-summary")).toHaveTextContent("0/2 approved");
    fireEvent.click(screen.getByRole("button",{name:"Add a rework requirement"}));
    fireEvent.change(screen.getByRole("textbox"),{target:{value:"Check disabled departments"}});
    for (stage of ["accepted","replaced"] as const) {
      await act(async()=>{await client.invalidateQueries({queryKey:workflowKeys.execution("ws","directory")});});
      await waitFor(()=>expect(screen.getByDisplayValue("Check disabled departments")).toHaveAttribute("readonly"));
      expect(screen.queryByRole("button",{name:"Save requirement"})).not.toBeInTheDocument();
      if(stage==="accepted")expect(screen.getByTestId("workflow-join-summary")).toHaveTextContent("1/2 approved");
    }
    fireEvent.click(screen.getByRole("button",{name:"Add a rework requirement"}));
    expect(screen.getByRole("textbox",{name:"What needs to change?"})).toHaveValue("");
    expect(api.requestJSON.mock.calls.some(([path])=>path.endsWith("/execution/rework"))).toBe(false);
  } finally { view.unmount();client.clear(); }
});

it("lets a reviewer keep downstream work and sends only the selected node's scope",async()=>{
  const data = wire(["review","accepted","accepted"]);
  const status = {...data, nodes:data.nodes.map(item=>({...item,rework_restarts_round:true}))};
  api.requestJSON.mockImplementation(async(path:string)=>path.endsWith("/config")?{enabled:true,supports_node_only_rework:true}:status);
  const {client,view}=mount();
  try {
    const card = within(await screen.findByTestId("workflow-decision-card"));
    fireEvent.click(card.getByRole("button",{name:"Request rework"}));
    const only = await card.findByRole("radio",{name:"Redo this step only"});
    const all = card.getByRole("radio",{name:"Redo this step and affected downstream steps"});
    expect(all).toBeChecked();
    expect(card.getByText("Work to repeat").parentElement).toHaveTextContent("Deploy directory search");
    fireEvent.change(card.getByRole("textbox"),{target:{value:"Correct the release note"}});
    fireEvent.click(only);
    expect(card.queryByText("Work to repeat")).toBeNull();
    fireEvent.click(card.getByText("Keep current work (2 nodes)"));
    expect(card.getByText("Backend MR review / Deploy directory search")).toBeVisible();
    fireEvent.click(all);
    expect(card.getByText("Work to repeat")).toBeVisible();
    fireEvent.click(only);
    fireEvent.click(card.getByRole("button",{name:"Confirm rework"}));
    await waitFor(()=>expect(api.requestJSON.mock.calls.some(([path])=>path.endsWith("/execution/rework"))).toBe(true));
    const input=api.requestJSON.mock.calls.find(([path])=>path.endsWith("/execution/rework"))?.[1];
    expect(JSON.parse(input.body)).toMatchObject({node_id:"web",node_only:true,round:2,dispatch_epoch:4,issue_revision:7,reason:"Correct the release note"});
    expect(JSON.parse(input.body)).not.toHaveProperty("observed_downstream_ids");
  } finally {view.unmount();client.clear();}
});

it("counts the delivery consumed by the current join through a node-only rework",async()=>{
  const data = wire(["running","accepted","review"]);
  const nodes = [
    {...data.nodes[0],round:3,retained_from_round:2},
    data.nodes[1],
    {...data.nodes[2],input_rounds:{web:2,api:2}},
  ];
  api.requestJSON.mockImplementation(async(path:string)=>path.endsWith("/config")?{enabled:true}:{...data,nodes});
  const {client,view}=mount();
  try {
    const card = within(await screen.findByTestId("workflow-decision-card"));
    expect(card.getByTestId("workflow-join")).toHaveTextContent("2 / 2");
    expect(card.getByRole("button",{name:"Accept this round"})).toBeEnabled();
  } finally {view.unmount();client.clear();}
});

it("submits the selected upstream node and its observed delivery, keeping the sibling intact",async()=>{
  const data=wire(["accepted","accepted","review"]);
  data.nodes[0]={...data.nodes[0]!,allowed_actions:["rework"],round:5,dispatch_epoch:9};
  data.issue_facts[0]!.revision=23;
  api.requestJSON.mockImplementation(async(path:string)=>path.endsWith("/config")?{enabled:true}:data);
  const {client,view}=mount();
  try {
    const card=await screen.findByTestId("workflow-decision-card");
    fireEvent.click(within(card).getByRole("button",{name:"Request rework"}));
    fireEvent.click(within(card).getByRole("radio",{name:/Return to Frontend MR review/}));
    const scope=within(card).getByTestId("workflow-rework-scope");
    expect(scope).toHaveTextContent("Rework starts at “Frontend MR review”");
    expect(scope).toHaveTextContent("Deploy directory search");
    expect(scope).toHaveTextContent("Keep current work (1 nodes)");
    fireEvent.change(within(card).getByRole("textbox"),{target:{value:"Fix nested filtering"}});
    fireEvent.click(within(card).getByRole("button",{name:"Return to Frontend MR review"}));
    await waitFor(()=>expect(api.requestJSON.mock.calls.some(([path])=>path.endsWith("/execution/rework"))).toBe(true));
    const input=api.requestJSON.mock.calls.find(([path])=>path.endsWith("/execution/rework"))?.[1];
    expect(JSON.parse(input.body)).toMatchObject({node_id:"web",round:5,dispatch_epoch:9,issue_revision:23,reason:"Fix nested filtering",observed_downstream_ids:["deploy"]});
  } finally {view.unmount();client.clear();}
});

it("previews the current revision and lets reviewers remove outdated selections at the evidence limit",async()=>{
  const status=wire(["accepted","review","waiting"]);
  api.requestJSON.mockImplementation(async(path:string)=>path.endsWith("/config")?{enabled:true,supports_status_intent:true}:status);
  const files=Array.from({length:17},(_,i)=>({id:"id"+i,filename:"file"+i}));
  api.listAttachments.mockResolvedValue(files);
  const pr={id:"mr",html_url:"https://example.test/mr/8",number:8,repo_name:"backend",title:"Directory filter",head_sha:"12345678abcd"};
  api.listIssuePullRequests.mockResolvedValue({pull_requests:[pr]});
  const {client,view}=mount();
  try {
    const card=within(await screen.findByTestId("workflow-decision-card"));
    expect(await card.findByText("12345678")).toBeVisible();
    fireEvent.click(card.getByText("Choose acceptance evidence (optional)"));
    await card.findByRole("checkbox",{name:"file0"});
    for(const item of files.slice(0,16))fireEvent.click(card.getByRole("checkbox",{name:item.filename}));
    expect(card.getByRole("checkbox",{name:"file16"})).toHaveAttribute("aria-disabled", "true");
    fireEvent.click(card.getByRole("checkbox",{name:"Directory filter"}));
    api.listAttachments.mockResolvedValue(files.slice(1));
    api.listIssuePullRequests.mockResolvedValue({pull_requests:[{...pr,head_sha:"def45678abcd"}]});
    await act(async()=>{await client.invalidateQueries()});
    await waitFor(()=>expect(card.getByRole("checkbox",{name:"Directory filter"})).not.toBeChecked());
    const clear=card.getAllByRole("button",{name:"Deselect"});
    expect(clear).toHaveLength(2);
    fireEvent.click(clear[0]!);
    expect(card.getByRole("checkbox",{name:"file16"})).not.toHaveAttribute("aria-disabled", "true");
    fireEvent.click(card.getByRole("checkbox",{name:"Directory filter"}));
    expect(card.queryByRole("button",{name:"Deselect"})).toBeNull();
    fireEvent.click(card.getByRole("button",{name:"Accept this round"}));
    await waitFor(()=>expect(api.requestJSON.mock.calls.some(([url])=>url.endsWith("/execution/accept"))).toBe(true));
    const input=api.requestJSON.mock.calls.find(([url])=>url.endsWith("/execution/accept"))?.[1];
    expect(JSON.parse(input.body).acceptance_evidence.merge_requests).toEqual([{url:pr.html_url,head_sha:"def45678abcd"}]);
  } finally {view.unmount();client.clear();}
});

it("keeps a selected MR and note while the reviewer checks the other chat card", async () => {
  const doc=documentSchema.parse({id:"directory",workspace_id:"ws",issue_id:"parent",chat_session_id:"original",
    active_revision:2,version:2,kind:"reference",name:"Directory",graph,active_graph:graph,created_at:"now",updated_at:"now"});
  const client=new QueryClient({defaultOptions:{queries:{retry:false}}});
  api.requestJSON.mockResolvedValue({enabled:true,supports_status_intent:true});
  api.listAttachments.mockResolvedValue([]);
  api.listIssuePullRequests.mockResolvedValue({pull_requests:[
    {id:"mr",html_url:"https://example.test/mr/8",number:8,repo_name:"backend",title:"Directory filter",head_sha:"12345678abcd"},
  ]});
  const view=renderWithI18n(<QueryClientProvider client={client}>
    <ChatWorkflowDecisions sessionId="original" wsId="ws" document={doc}
      execution={workflowExecutionSchema.parse(wire(["review","review","waiting"]))} stale={false} onRetry={()=>{}}/>
  </QueryClientProvider>);
  try {
    const toggle=screen.getByRole("button",{name:"Backend MR review"});
    fireEvent.click(toggle);
    const second=within(await screen.findByRole("region",{name:"Backend MR review"}));
    fireEvent.click(await second.findByText("Choose acceptance evidence (optional)"));
    fireEvent.click(await second.findByRole("checkbox",{name:"Directory filter"}));
    fireEvent.change(second.getByRole("textbox",{name:"Review conclusion"}),{target:{value:"Verified the selected head"}});
    fireEvent.click(screen.getByRole("button",{name:"Frontend MR review"}));
    await waitFor(()=>expect(screen.queryByDisplayValue("Verified the selected head")).toBeNull());
    fireEvent.click(toggle);
    expect(await screen.findByDisplayValue("Verified the selected head")).toBeVisible();
    expect(screen.getByRole("checkbox",{name:"Directory filter"})).toBeChecked();
    expect(api.requestJSON.mock.calls.some(([path])=>path.endsWith("/execution/accept"))).toBe(false);
  } finally {view.unmount();client.clear();}
});

it("keeps evidence tied to the observed revision when a same-round delivery changes",async()=>{
  const base=wire(["accepted","review","waiting"]);
  let revision=7;
  api.requestJSON.mockImplementation(async(path:string)=>path.endsWith("/config")?{enabled:true,supports_status_intent:true}:{
    ...base,issue_facts:base.issue_facts.map(f=>f.id==="issue-api"?{...f,revision}:f),
  });
  api.listAttachments.mockResolvedValue([]);
  api.listIssuePullRequests.mockResolvedValue({pull_requests:[]});
  const {client,view}=mount();
  try {
    const card=within(await screen.findByTestId("workflow-decision-card"));
    expect(card.getByRole("button",{name:"Accept this round"})).toHaveTextContent("Deploy directory search");
    fireEvent.click(await card.findByText("Choose acceptance evidence (optional)"));
    fireEvent.change(await card.findByRole("textbox",{name:"Review conclusion"}),{target:{value:"Verified the selected head"}});
    revision=8;
    await act(async()=>{await client.invalidateQueries({queryKey:workflowKeys.execution("ws","directory")});});
    const reviewed=await card.findByRole("button",{name:"Reviewed revision 8"});
    expect(card.queryByRole("button",{name:"Accept this round"})).toBeNull();
    expect(card.getByDisplayValue("Verified the selected head")).toBeVisible();
    fireEvent.click(reviewed);
    expect(api.requestJSON.mock.calls.some(([url])=>url.endsWith("/execution/accept"))).toBe(false);
    fireEvent.click(card.getByRole("button",{name:"Accept this round"}));
    await waitFor(()=>expect(api.requestJSON.mock.calls.some(([url])=>url.endsWith("/execution/accept"))).toBe(true));
    const input=api.requestJSON.mock.calls.find(([url])=>url.endsWith("/execution/accept"))?.[1];
    expect(JSON.parse(input.body)).toMatchObject({issue_revision:8,acceptance_evidence:{note:"Verified the selected head"}});
  } finally {view.unmount();client.clear();}
});

it("previews manual ownership and lets the owner review a completed manual result after rework", async () => {
  const base = wire(["review","accepted","released"]);
  const data = { ...base, nodes: base.nodes.map(n=>n.node_id==="deploy"?{...n,dependency_accepted:true}:n) };
  api.requestJSON.mockImplementation(async(path:string)=>path.endsWith("/config")?{enabled:true}:data);
  const {client,view}=mount();
  try {
    const card = await screen.findByTestId("workflow-decision-card");
    fireEvent.click(within(card).getByRole("button",{name:"Request rework"}));
    expect(within(card).getByText(/The current owner keeps the task/)).toBeVisible();
    const next = wire(["accepted","accepted","released"]);
    next.nodes[2]!.allowed_actions=["accept"];
    next.nodes[2]!.reason="workflow_acceptance_required";
    next.issue_facts[2]!.status="done";
    act(()=>client.setQueryData(workflowKeys.execution("ws","directory"),workflowExecutionSchema.parse(next)));
    const target = await screen.findByRole("region",{name:"Deploy directory search"});
    expect(within(target).getByText(/Manual control · Review again/)).toBeVisible();
    fireEvent.click(within(target).getByRole("button",{name:"Accept this round"}));
    await waitFor(()=>expect(api.requestJSON.mock.calls.some(([path,options])=>path.endsWith("/execution/accept") && JSON.parse(options.body).node_id==="deploy")).toBe(true));
  } finally {view.unmount();client.clear();}
});

it("reviews an unassigned parallel branch from the team inbox using live round and issue identity", async () => {
  const row = {document_id:"directory", issue_id:"issue-api", identifier:"DIR-2", title:"API checks", parent_title:"Directory",state:"review",round:1};
  const doc = {id:"directory",workspace_id:"ws",issue_id:"parent",version:2,kind:"reference",name:"Directory",graph,active_graph:graph,created_at:"now",updated_at:"now"};
  const client = new QueryClient({defaultOptions:{queries:{retry:false}}});
  let accepted = false;
  api.requestJSON.mockImplementation(async (path:string) => {
    if (path.endsWith("/config")) return {enabled:true,supports_status_intent:true,supports_node_only_rework:true};
    if (path.includes("/library?")) return {items:path.includes("view=decisions") && !accepted ? [row] : []};
    if (path.endsWith("/references/directory")) return doc;
    if (path.endsWith("/accept")) accepted = true;
    return wire(["review",accepted?"accepted":"review","waiting"]);
  });
  api.listAttachments.mockResolvedValue([]);
  api.listIssuePullRequests.mockResolvedValue({pull_requests:[
    {id:"ok",number:1,repo_name:"web",head_sha:"abcdefghi",checks_conclusion:"passed"},
    {id:"bad",number:2,repo_name:"server",head_sha:"987654321",checks_conclusion:"failed"},
    {id:"old",number:3,repo_name:"old",snapshot_stale:true,checks_conclusion:"passed"},
  ]});
  const view = renderWithI18n(<QueryClientProvider client={client}><ReviewInbox wsId="ws"/></QueryClientProvider>);
  try {
    fireEvent.click(screen.getAllByRole("button",{name:"Workspace"})[0]!);
    expect(await screen.findByText("Checks failed")).toBeVisible();
    expect(screen.getByText("server #2")).toBeVisible();
    expect(screen.getByText("CI passed 1/3")).toBeVisible();
    expect(screen.getByTestId("workflow-join-summary")).toHaveTextContent("Frontend MR review");
    fireEvent.click(screen.getByRole("button",{name:"Request rework"}));
    fireEvent.click(await screen.findByRole("radio",{name:"Redo this step only"}));
    expect(screen.getByText("Waiting for the new delivery").parentElement).toHaveTextContent("Deploy directory search");
    fireEvent.click(screen.getByRole("button",{name:"Cancel"}));
    expect(api.requestJSON.mock.calls.some(([path])=>path.endsWith("/rework"))).toBe(false);
    expect(accepted).toBe(false);
    fireEvent.click(screen.getByRole("button",{name:"Accept this round"}));
    expect(await screen.findByText("No pending workflow reviews in this workspace.")).toBeVisible();
    const writes = api.requestJSON.mock.calls.filter(([path])=>path.endsWith("/accept"));
    expect(writes).toHaveLength(1);
    expect(JSON.parse(writes[0]![1].body)).toMatchObject({node_id:"api", round:2,dispatch_epoch:4,issue_revision:7});
  } finally {view.unmount();client.clear();}
});

it("keeps the displayed chat branch across reorder and never swaps a vanished target for a different approval",async()=>{
  const client = new QueryClient({defaultOptions:{queries:{retry:false}}});
  const retry=vi.fn();
  api.requestJSON.mockResolvedValue({enabled:true});
  const chat=(states:string[], reverse=false, hash="hash", stale=false)=>{
    const activeGraph={...graph,nodes:reverse?[...graph.nodes].reverse():graph.nodes};
    const doc=documentSchema.parse({id:"directory",workspace_id:"ws",issue_id:"parent",chat_session_id:"original",
      active_revision:2,version:2,kind:"reference",name:"Directory",graph,active_graph:activeGraph,active_plan_hash:hash,created_at:"now",updated_at:"now"});
    return <QueryClientProvider client={client}><ChatWorkflowDecisions sessionId="original" wsId="ws" document={doc}
      execution={workflowExecutionSchema.parse(wire(states))} stale={stale} onRetry={retry}/></QueryClientProvider>;
  };
  const view=renderWithI18n(chat(["review","review","waiting"]));
  try {
    view.rerender(chat(["review","review","waiting"],true));
    expect(screen.getByRole("region",{name:"Frontend MR review"})).toBeVisible();
    view.rerender(chat(["accepted","review","waiting"]));
    expect(screen.queryByRole("button",{name:"Accept this round"})).toBeNull();
    fireEvent.click(screen.getByRole("button",{name:"Backend MR review"}));
    expect(screen.getByRole("region",{name:"Backend MR review"})).toBeVisible();
    view.rerender(chat(["accepted","review","waiting"],false,"old-plan"));
    expect(screen.queryByRole("button",{name:"Accept this round"})).toBeNull();
    await waitFor(()=>expect(retry).toHaveBeenCalledTimes(1));
    view.rerender(chat(["accepted","review","waiting"],false,"old-plan",true));
    expect(screen.getByRole("alert")).toBeVisible();
    expect(retry).toHaveBeenCalledTimes(1);
    fireEvent.click(within(screen.getByRole("alert")).getByRole("button"));
    expect(retry).toHaveBeenCalledTimes(2);
    view.rerender(chat(["accepted","review","waiting"]));
    expect(screen.getByRole("button",{name:"Accept this round"})).toBeEnabled();
  } finally {view.unmount();client.clear();}
});

it("refreshes a mismatched plan and keeps the same inbox task selected across arrivals and removals",async()=>{
  const rows=definitions.slice(0,2).map(([id,title])=>({document_id:"directory",issue_id:"issue-"+id,
    identifier:"DIR-"+id,title,parent_title:"Directory",state:"review",round:2}));
  let items=rows.slice(0,1);
  const doc={id:"directory",workspace_id:"ws",issue_id:"parent",version:2,kind:"reference",name:"Directory",graph,active_graph:graph,created_at:"now",updated_at:"now"};
  const client=new QueryClient({defaultOptions:{queries:{retry:false,staleTime:Infinity}}});
  let reads=0;
  api.requestJSON.mockImplementation(async(path:string)=>{
    if(path.endsWith("/config"))return {enabled:true};
    if(path.includes("/library?"))return {items};
    if(path.endsWith("/references/directory"))return {...doc,active_plan_hash:++reads===1?"old-plan":"hash"};
    return wire(["review","review","waiting"]);
  });
  const view=renderWithI18n(<QueryClientProvider client={client}><ReviewInbox wsId="ws"/></QueryClientProvider>);
  const refresh=()=>act(async()=>{await client.invalidateQueries({queryKey:[...workflowKeys.all("ws"),"library"]});});
  try {
    expect(await screen.findByRole("button",{name:"Accept this round"})).toBeEnabled();
    expect(reads).toBe(2);
    items=[...rows].reverse();
    await refresh();
    await waitFor(()=>expect(screen.getByRole("button",{name:/DIR-api/})).toBeVisible());
    expect(screen.getByRole("region",{name:"Frontend MR review"})).toBeVisible();
    items=rows.slice(1);
    await refresh();
    await waitFor(()=>expect(screen.queryByRole("button",{name:/DIR-web/})).toBeNull());
    expect(screen.queryByRole("button",{name:"Accept this round"})).toBeNull();
    fireEvent.click(screen.getByRole("button",{name:/DIR-api/}));
    expect(await screen.findByRole("region",{name:"Backend MR review"})).toBeVisible();
    expect(api.requestJSON.mock.calls.some(([path])=>path.endsWith("/accept"))).toBe(false);
  } finally {view.unmount();client.clear();}
});

it("does not promise to restart an already accepted successor after an isolated review", async()=>{
  const data=wire(["review","accepted","accepted"]);
  const nodes=[
    {...data.nodes[0],round:3,retained_from_round:2},
    data.nodes[1],
    {...data.nodes[2],input_rounds:{web:2,api:2}},
  ];
  api.requestJSON.mockImplementation(async(path:string)=>path.endsWith("/config")?{enabled:true}:{...data,nodes});
  const {client,view}=mount();
  try {
    const card=within(await screen.findByTestId("workflow-decision-card"));
    expect(card.getByText("Acceptance lets the workflow finish.")).toBeVisible();
    expect(card.queryByText("Deploy directory search")).toBeNull();
  } finally {view.unmount();client.clear();}
});
