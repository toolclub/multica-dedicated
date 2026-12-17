import "../../test/workflow-i18n";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, renderHook, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState, type ComponentProps } from "react";
import { ApiError } from "@multica/core/api";
import { documentSchema, workflowReferencesOptions, useWorkflowDraftStore } from "@multica/core/seeyon/workflows";
const state = vi.hoisted(() => ({
  enabled: true,
  proposalReady: false,
  confirmSend: vi.fn(async (_text: string) => true),
  title: "Review",
  activeTitle: "Review",
  version: 3,
  planHash: "plan",
  userId: "alice",
  request: vi.fn(),
  dialogMounts: vi.fn(),
  dialogUnmounts: vi.fn(),
}));
vi.mock("@multica/core/api", async () => ({
  ...(await vi.importActual("@multica/core/api")),
  api: { requestJSON: state.request },
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (selector: (s: unknown) => unknown) =>
      selector({ user: { id: state.userId } }),
    { getState: () => ({ user: { id: state.userId } }) },
  ),
}));
vi.mock("@multica/core/paths", async () => ({
  ...(await vi.importActual("@multica/core/paths")),
  useWorkspacePaths: () => ({ settings: () => "/ws/settings" }),
}));
vi.mock("../../navigation", () => ({
  AppLink: (props: ComponentProps<"a">) => <a {...props} />,
}));
vi.mock("./workflow-dialog", async () => {
  const { useEffect } = await import("react");
  return {
    WorkflowDialog: ({ document, readOnly, executionReadOnly }: { document?: { version: number; name: string }; readOnly?:boolean; executionReadOnly?:boolean }) => {
      useEffect(() => { state.dialogMounts(); return () => { state.dialogUnmounts(); }; }, []);
      return <div role="dialog" data-read-only={String(readOnly)} data-execution-read-only={String(executionReadOnly)}>Workflow editor: {document?.name} v{document?.version}</div>;
    },
  };
});
import { IssueWorkflowReference, useWorkflowAttachment } from "./workflow-attachment";
vi.mock("./issue-execution-map", () => ({ IssueExecutionMap: () => <div data-testid="workflow-execution-map"/> }));
const graph = (title: string) => ({
  nodes: [
    {
      id: "n",
      title,
      description: "Check result",
      assignee: { type: "member", id: "alice", name: "Alice" },
      position: { x: 0, y: 0 },
    },
  ],
  edges: [],
});
const wire = () => ({
  id: "doc",
  workspace_id: "ws",
  kind: "reference",
  name: "Review",
  active_name: state.activeTitle,
  version: state.version,
  active_plan_hash: state.planHash,
  graph: graph(state.title),
  active_graph: graph("Review"),
  active_revision: 2,
  proposal_ready: state.proposalReady,
  created_at: "now",
  updated_at: "now",
});
type ComposeOptions = Parameters<typeof useWorkflowAttachment>[4];
function Harness({ bound = true, compose }: { bound?: boolean; compose?: ComposeOptions }) {
  const a = useWorkflowAttachment(
    "ws",
    bound ? { chatSessionId: "chat" } : {},
    "new-chat",
    true,
    compose,
  );
  const [result, setResult] = useState("");
  return (
    <>
      {a.withConfirmation(async (text, planHash) => {
        if (!(await state.confirmSend(text))) return false;
        const prepared = await a.prepare(planHash);
        setResult(JSON.stringify(prepared));
        return prepared !== false;
      })}
      <button
        onClick={async () =>
          setResult(JSON.stringify(await a.prepare()) ?? "none")
        }
      >
        Send
      </button>
      <button onClick={a.clear}>Clear sent workflow</button>
      <button onClick={() => a.handleSendError(new ApiError("not ready", 409, "", {code:"workflow_proposal_not_ready"}))}>Refused confirmation</button>
      <output>{result}</output>
    </>
  );
}
function mount(bound = true, compose?: ComposeOptions) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const rendered = render(
    <QueryClientProvider client={client}>
      <Harness bound={bound} compose={compose} />
    </QueryClientProvider>,
  );
  return {...rendered,client};
}
beforeEach(() => {
  state.dialogMounts.mockClear();
  state.dialogUnmounts.mockClear();
  state.enabled = true;
  state.proposalReady = false;
  state.confirmSend.mockClear();
  state.title = "Review";
  state.activeTitle = "Review";
  state.version = 3;
  state.planHash = "plan";
  state.userId = "alice";
  useWorkflowDraftStore.setState({ references: {}, editors: {}, storageFailed: false });
  state.request
    .mockReset()
    .mockImplementation(async (path: string) =>
      path.includes("/execution") ? {state:"unconfirmed",version:1,plan_hash:"plan",nodes:[],allowed_actions:["confirm"]} : path.endsWith("/config")
        ? { enabled: state.enabled }
        : path.includes("/references?")
          ? [wire()]
          : wire(),
    );
});
describe("workflow composer attachment", () => {
  it("links a reopened template conversation to its editor without asking for execution or attaching a plan", async () => {
    state.request.mockImplementation(async (path: string) =>
      path.endsWith("/config") ? { enabled: true } : [{ ...wire(), kind: "template", panel_chat: true }],
    );
    mount();
    const link = await screen.findByRole("link", { name: /Review/ });
    expect(link.getAttribute("href")).toContain("tab=workflow-orchestration&workflowTemplate=doc");
    expect(screen.queryByTestId("workflow-attachment")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("none"));
    expect(state.request.mock.calls.some(([path]) => path.includes("/execution"))).toBe(false);
  });
  it("reserves a separate turn for applied plans and panel chats, leaving plain discussion steerable", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const owner = { chatSessionId: "chat" };
    const { result } = renderHook(() => useWorkflowAttachment("ws", owner, "new-chat"), {
      wrapper: ({ children }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>,
    });
    const key = workflowReferencesOptions("ws", owner).queryKey;
    await waitFor(() => expect(result.current.queueFollowUp).toBe(true));
    act(() => { client.setQueryData(key, []); });
    await waitFor(() => expect(result.current.queueFollowUp).toBe(false));
    act(() => { client.setQueryData(key, [documentSchema.parse({ ...wire(), panel_chat: true, issue_id: "parent" })]); });
    await waitFor(() => expect(result.current.queueFollowUp).toBe(true));
    act(() => { client.setQueryData(key, [documentSchema.parse({ ...wire(), chat_session_id: "chat", active_name: "Old" })]); });
    await waitFor(() => expect(result.current.queueFollowUp).toBe(false));
  });
  it("blocks an attached workflow when the switch response is malformed instead of treating it as disabled", async () => {
    state.request.mockImplementation(async (path: string) => path.endsWith("/config") ? { enabled: "invalid" } : [wire()]);
    mount();
    await screen.findByRole("button", { name: /Workflow: Review/ });
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("false"));
    expect(screen.getByRole("alert")).toHaveTextContent("Could not load workflows");
  });
  it.each(["network", "malformed"])("does not mistake a %s existing-reference lookup for an empty canvas", async (failure) => {
    state.request.mockImplementation(async (path: string) => {
      if (path.endsWith("/config")) return { enabled: true };
      if (failure === "network") throw new Error("offline");
      return { references: [] };
    });
    mount();
    expect(await screen.findByRole("alert")).toHaveTextContent("may be out of date");
    expect(screen.getByRole("button", { name: /^Workflow$/ })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("false"));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    state.request.mockImplementation(async (path: string) => path.endsWith("/config") ? { enabled: true } : path.includes("/references?") ? [wire()] : wire());
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("button", { name: /Workflow: Review/ })).toBeEnabled();
    await waitFor(() => expect(screen.queryByText("Could not load workflows")).not.toBeInTheDocument());
  });
  it("requires explicit confirmation before removing an unsaved local draft", async () => {
    const key = "ws:alice:new-chat:new";
    useWorkflowDraftStore.getState().setEditorDraft(key, { name: "Local plan", graph: graph("Review"), dirty: true, picker: false, expanded: false });
    mount(false);
    await waitFor(() => expect(screen.getByRole("button", { name: "Remove attachment" })).toBeEnabled());
    fireEvent.click(screen.getByRole("button", { name: "Remove attachment" }));
    fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Cancel" }));
    expect(useWorkflowDraftStore.getState().editors[key]).toBeDefined();
    fireEvent.click(screen.getByRole("button", { name: "Remove attachment" }));
    fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Remove attachment" }));
    await waitFor(() => expect(useWorkflowDraftStore.getState().editors[key]).toBeUndefined());
  });
  it("shows a recovery instruction when device storage cannot keep the draft", async () => {
    useWorkflowDraftStore.getState().setEditorDraft("ws:alice:new-chat:new", { name: "Local plan", graph: graph("Review"), dirty: true, picker: false, expanded: false });
    useWorkflowDraftStore.setState({ storageFailed: true });
    mount(false);
    expect(await screen.findByRole("alert")).toHaveTextContent("Save a draft before leaving the page");
  });
  it("blocks a locally cached unsaved workflow before creating a chat or reading a server document", async () => {
    useWorkflowDraftStore.getState().setEditorDraft("ws:alice:new-chat:new", {
      name: "Unsaved plan", graph: graph("Local review"), dirty: true, picker: false, expanded: false,
    });
    mount(false);
    await screen.findByText(/Workflow: Unsaved plan/);
    expect(screen.getByText("Local draft · not applied")).toBeInTheDocument();
    await waitFor(() => expect(screen.getByRole("button", { name: "Remove attachment" })).toBeEnabled());
    fireEvent.click(screen.getByText("Send"));
    await screen.findByRole("dialog");
    expect(screen.getByRole("alert")).toHaveTextContent("Save and attach the workflow before sending");
    expect(screen.getByRole("status")).toHaveTextContent("false");
    expect(state.request.mock.calls.some(([path]) => String(path).includes("/references"))).toBe(false);
  });
  it("does not send an old applied revision when this conversation has cached local edits", async () => {
    useWorkflowDraftStore.getState().setEditorDraft("ws:alice:new-chat:chat", {
      name: "Review", graph: graph("Unapplied change"), dirty: true, picker: false, expanded: false, documentId: "doc", baseVersion: 3,
    });
    mount();
    await screen.findByText(/Workflow: Review/);
    await waitFor(() => expect(screen.getByRole("button", { name: "Remove attachment" })).toBeEnabled());
    fireEvent.click(screen.getByText("Send"));
    await screen.findByRole("dialog");
    expect(screen.getByRole("status")).toHaveTextContent("false");
  });
  it.each(["references", "config"])("waits for initial %s on fast send after reopening a chat with a failed draft", async (pending) => {
    let release!: () => void;
    const ready = new Promise<void>((resolve) => { release = resolve; });
    const doc = { ...wire(), chat_session_id: "chat", graph: graph("Unapplied node") };
    state.request.mockImplementation(async (path: string) => {
      if (path.includes("/" + pending)) await ready;
      if (path.endsWith("/config")) return { enabled: true };
      if (path.includes("/execution")) return { state: "active", version: 1, plan_hash: "plan", nodes: [] };
      return path.includes("/references?") ? [doc] : doc;
    });
    mount();
    if (pending === "config") await screen.findByRole("button", { name: /Workflow: Review/ });
    else await screen.findByRole("button", { name: /^Workflow$/ });
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await act(async () => { release(); });
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("none"));
    expect(state.request.mock.calls.some(([path]) => String(path).endsWith("/references/doc"))).toBe(true);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
  it("sends a discussion without consuming local edits on the same saved chat reference", async () => {
    const draft = { ...wire(), chat_session_id: "chat" };
    state.request.mockImplementation(async (path: string) =>
      path.endsWith("/config") ? { enabled: true } :
        path.includes("/references?") ? [draft] : draft,
    );
    const scope = "ws:alice:new-chat:chat";
    useWorkflowDraftStore.getState().setEditorDraft(scope, {
      name: "New local title", graph: graph("Unapplied change"), dirty: true,
      picker: false, expanded: false, documentId: "doc", baseVersion: 3,
    });
    mount();
    await screen.findByRole("button", { name: /Workflow: New local title/ });
    await waitFor(() => expect(screen.getByRole("button", {name:"Remove attachment"})).toBeEnabled());
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await screen.findByText("none", {selector:"output"});
    expect(useWorkflowDraftStore.getState().editors[scope]?.dirty).toBe(true);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
  it("sends the applied revision after rechecking the document", async () => {
    mount();
    await screen.findByText(/Workflow: Review/);
    fireEvent.click(screen.getByText("Send"));
    await waitFor(() =>
      expect(screen.getByRole("status").textContent).toContain(
        '"workflow_revision":2',
      ),
    );
    expect(state.request).toHaveBeenCalledWith(
      "/api/seeyon/workflows/references/doc",
      expect.anything(),
    );
  });
  it.each([null, 2])("lets the same chat correct a saved draft with applied revision %s", async (revision) => {
    const draft = { ...wire(), chat_session_id: "chat", active_revision: revision, active_graph: revision ? graph("Review") : null, graph: { nodes: [], edges: [] } };
    state.request.mockImplementation(async (path: string) => {
      if (path.endsWith("/config")) return { enabled: true };
      return path.includes("/references?") ? [draft] : draft;
    });
    mount();
    await screen.findByText(/Workflow: Review/);
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await screen.findByText("none", { selector: "output" });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Workflow: Review/ })).toBeEnabled();
  });
  it("keeps incomplete draft out of send and opens the editor", async () => {
    state.title = "";
    mount();
    await screen.findByText(/Workflow: Review/);
    fireEvent.click(screen.getByText("Send"));
    await screen.findByRole("dialog");
    expect(screen.getByRole("alert")).toHaveTextContent("Complete");
    expect(screen.getByRole("status")).toHaveTextContent("false");
  });
  it("rejects a renamed but unapplied document", async () => {
    state.activeTitle = "Old name";
    mount();
    await screen.findByText(/Workflow: Review/);
    fireEvent.click(screen.getByText("Send"));
    await screen.findByRole("dialog");
    expect(screen.getByRole("status")).toHaveTextContent("false");
    expect(screen.getByRole("alert")).toHaveTextContent("Save and attach");
  });
  it("allows ordinary sending after disabling workflows and preserves the read-only entry", async () => {
    state.enabled = false;
    mount();
    await screen.findByText(/Workflows are disabled/);
    fireEvent.click(screen.getByText("Send"));
    await waitFor(() =>
      expect(screen.getByRole("status")).toHaveTextContent("none"),
    );
    expect(
      screen.getByRole("button", { name: /Workflow: Review/ }),
    ).toBeEnabled();
    fireEvent.click(screen.getByRole("button",{name:/Workflow: Review/}));
    expect(await screen.findByRole("dialog")).toHaveAttribute("data-read-only","true");
    expect(screen.getByRole("dialog")).toHaveAttribute("data-execution-read-only","false");
  });
  it("does not load another account's private new-chat draft", async () => {
    useWorkflowDraftStore.setState({
      references: { "ws:alice:new-chat": "alice-doc" },
    });
    state.userId = "bob";
    mount(false);
    await screen.findByRole("button", { name: "Workflow" });
    expect(
      state.request.mock.calls.some(([path]) =>
        String(path).includes("alice-doc"),
      ),
    ).toBe(false);
  });
  it("rechecks a remotely disabled switch before sending an attached reference", async () => {
    mount();
    await screen.findByText(/Workflow: Review/);
    state.enabled = false;
    fireEvent.click(screen.getByText("Send"));
    await waitFor(() =>
      expect(screen.getByRole("status")).toHaveTextContent("none"),
    );
    expect(
      await screen.findByText(/Workflows are disabled/),
    ).toBeInTheDocument();
  });
});


it("sends proposal confirmation through the ordinary chat callback and hides it for unsaved edits", async () => {
  state.proposalReady = true;
  const view = mount();
  fireEvent.click(await screen.findByRole("button", {name:"Use this plan"}));
  await waitFor(()=>expect(state.confirmSend).toHaveBeenCalledWith("I confirm the plan you just showed. Please arrange the tasks using this plan."));
  await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent('"workflow_confirm_plan_hash":"plan"'));
  expect(state.request.mock.calls.some(([path, init]) => String(path).endsWith("/execution/confirm") && init?.method === "POST")).toBe(false);
  view.unmount();
  useWorkflowDraftStore.getState().setEditorDraft("ws:alice:new-chat:chat", {name:"New draft",graph:graph("Changed"),dirty:true,picker:false,expanded:false});
  mount();
  await screen.findByRole("button", {name:/Workflow: New draft/});
  expect(screen.queryByRole("button",{name:"Use this plan"})).not.toBeInTheDocument();
});

it("does not confirm a stale proposal when the refreshed server document changed", async () => {
  state.proposalReady = true;
  mount();
  const button = await screen.findByRole("button",{name:"Use this plan"});
  state.proposalReady = false;
  fireEvent.click(button);
  expect(await screen.findByRole("alert")).toHaveTextContent("The plan changed");
  expect(state.confirmSend).not.toHaveBeenCalled();
});

it("keeps an existing plan reachable when dialogue confirmation is not ready", async () => {
  mount();
  fireEvent.click(await screen.findByRole("button", {name:"Review and confirm"}));
  expect(await screen.findByRole("dialog")).toHaveTextContent("Review");
  expect(state.confirmSend).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", {name:"Refused confirmation"}));
  expect(await screen.findByRole("alert")).toHaveTextContent("Chat confirmation is not ready");
  expect(state.request.mock.calls.some(([path])=>String(path).endsWith("/detach"))).toBe(false);
});

it("confirms an identical reapplied plan instead of rejecting its new revision number", async () => {
  state.proposalReady = true;
  mount();
  const button=await screen.findByRole("button",{name:"Use this plan"});
  state.version=9;
  fireEvent.click(button);
  await waitFor(()=>expect(state.confirmSend).toHaveBeenCalledOnce());
});

it("rejects changed plan content even when its proposal is ready", async () => {
  state.proposalReady=true;
  mount();
  const button=await screen.findByRole("button",{name:"Use this plan"});
  state.request.mockImplementation(async(path:string)=>path.includes("/execution")?{state:"unconfirmed",version:0,plan_hash:"different",nodes:[]}:path.endsWith("/config")?{enabled:true}:path.includes("/references?")?[wire()]:wire());
  fireEvent.click(button);
  expect(await screen.findByRole("alert")).toHaveTextContent("The plan changed");
  expect(state.confirmSend).not.toHaveBeenCalled();
});

it("keeps confirmation available and shows feedback when the normal sender refuses it", async () => {
  state.proposalReady = true;
  state.confirmSend.mockResolvedValueOnce(false);
  mount();
  fireEvent.click(await screen.findByRole("button",{name:"Use this plan"}));
  expect(await screen.findByRole("alert")).toHaveTextContent("Confirmation was not sent");
  expect(screen.getByRole("button",{name:"Use this plan"})).toBeEnabled();
  expect(state.request.mock.calls.some(([path]) => String(path).endsWith("/execution/confirm"))).toBe(false);
});


it("keeps an open workflow mounted when the bound reference query refreshes externally", async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={client}><IssueWorkflowReference wsId="ws" issueId="parent" /></QueryClientProvider>);
  fireEvent.click(await screen.findByRole("button", { name: /Workflow: Review/ }));
  const dialog = screen.getByRole("dialog");
  expect(state.dialogMounts).toHaveBeenCalledTimes(1);
  for (const version of [5, 7, 8]) {
    act(() => client.setQueryData(workflowReferencesOptions("ws", { issueId: "parent" }).queryKey, [documentSchema.parse({ ...wire(), name: "External plan", version })]));
    await waitFor(() => expect(screen.getByRole("dialog")).toHaveTextContent(`External plan v${version}`));
    expect(screen.getByRole("dialog")).toBe(dialog);
  }
  expect(state.dialogMounts).toHaveBeenCalledTimes(1);
  expect(state.dialogUnmounts).not.toHaveBeenCalled();
});

it("keeps an unsent dirty draft and reference through prepare off then success cleanup and reload",async()=>{
  const scope="ws:alice:new-chat:new";
  state.enabled=false;
  useWorkflowDraftStore.getState().setReference("ws:alice:new-chat","doc");
  useWorkflowDraftStore.getState().setEditorDraft(scope,{name:"Unsent edits",graph:graph("Unsent node"),dirty:true,picker:false,expanded:false});
  mount(false);
  await screen.findByText(/Workflows are disabled/);
  fireEvent.click(screen.getByRole("button",{name:"Send"}));
  await waitFor(()=>expect(screen.getByRole("status")).toHaveTextContent("none"));
  fireEvent.click(screen.getByRole("button",{name:"Clear sent workflow"}));
  useWorkflowDraftStore.setState({editors:{},references:{}});
  useWorkflowDraftStore.persist.rehydrate();
  expect(useWorkflowDraftStore.getState().editors[scope]?.name).toBe("Unsent edits");
  expect(useWorkflowDraftStore.getState().references["ws:alice:new-chat"]).toBe("doc");
});

it("consumes a successfully prepared reference but keeps newer unsent edits",async()=>{
  useWorkflowDraftStore.getState().setReference("ws:alice:new-chat","doc");
  mount(false);
  await screen.findByRole("button",{name:/Workflow: Review/});
  fireEvent.click(screen.getByRole("button",{name:"Send"}));
  await waitFor(()=>expect(screen.getByRole("status")).toHaveTextContent("workflow_reference_id"));
  useWorkflowDraftStore.getState().setEditorDraft("ws:alice:new-chat:new",{name:"Later edits",graph:graph("Later node"),dirty:true,picker:false,expanded:false});
  fireEvent.click(screen.getByRole("button",{name:"Clear sent workflow"}));
  expect(useWorkflowDraftStore.getState().references["ws:alice:new-chat"]).toBeUndefined();
  useWorkflowDraftStore.setState({editors:{},references:{}});
  useWorkflowDraftStore.persist.rehydrate();
  expect(useWorkflowDraftStore.getState().editors["ws:alice:new-chat:new"]?.name).toBe("Later edits");
});

it("clears an attached reference after normal successful preparation",async()=>{
  useWorkflowDraftStore.getState().setReference("ws:alice:new-chat","doc");
  mount(false);
  await screen.findByRole("button",{name:/Workflow: Review/});
  fireEvent.click(screen.getByRole("button",{name:"Send"}));
  await waitFor(()=>expect(screen.getByRole("status")).toHaveTextContent("workflow_reference_id"));
  fireEvent.click(screen.getByRole("button",{name:"Clear sent workflow"}));
  useWorkflowDraftStore.setState({references:{}});
  useWorkflowDraftStore.persist.rehydrate();
  expect(useWorkflowDraftStore.getState().references["ws:alice:new-chat"]).toBeUndefined();
});

it("does not consume a newer saved revision of the same reference after preparing an older snapshot",async()=>{
  useWorkflowDraftStore.getState().setReference("ws:alice:new-chat","doc");
  const view=mount(false);
  await screen.findByRole("button",{name:/Workflow: Review/});
  fireEvent.click(screen.getByRole("button",{name:"Send"}));
  await waitFor(()=>expect(screen.getByRole("status")).toHaveTextContent("workflow_reference_id"));
  view.client.setQueryData(["workspaces","ws","seeyon-workflows","reference","doc"],documentSchema.parse({...wire(),version:wire().version+1}));
  fireEvent.click(screen.getByRole("button",{name:"Clear sent workflow"}));
  expect(useWorkflowDraftStore.getState().references["ws:alice:new-chat"]).toBe("doc");
});

 it.each(["paused", "completed", "active"])("hides composer confirmation for an unchanged %s execution", async (status) => {
  state.proposalReady = true;
  state.request.mockImplementation(async (path:string) => path.includes("/execution")
    ? {state:status,version:1,plan_hash:"plan",nodes:[],allowed_actions:[]}
    : path.endsWith("/config") ? {enabled:true} : path.includes("/references?") ? [wire()] : wire());
  mount();
  await screen.findByRole("button",{name:/Workflow: Review/});
  await waitFor(() => expect(state.request.mock.calls.some(([path]) => String(path) === "/api/seeyon/workflows/references/doc/execution")).toBe(true));
  expect(screen.queryByRole("button",{name:"Use this plan"})).not.toBeInTheDocument();
});

it.each([false,true])("does not offer initial or fallback confirmation for a started changed plan with proposalReady=%s",async(proposalReady)=>{
  state.proposalReady=proposalReady;
  state.request.mockImplementation(async(path:string)=>path.includes("/execution")
    ? {state:"active",version:8,plan_hash:"plan",plan_changed:true,nodes:[],allowed_actions:["confirm","pause"]}
    : path.endsWith("/config") ? {enabled:true} : path.includes("/references?") ? [wire()] : wire());
  mount();
  await screen.findByRole("button",{name:/Workflow: Review/});
  await waitFor(()=>expect(state.request.mock.calls.some(([path])=>String(path)==="/api/seeyon/workflows/references/doc/execution")).toBe(true));
  expect(screen.queryByRole("button",{name:"Use this plan"})).not.toBeInTheDocument();
  expect(screen.queryByRole("button",{name:"Review and confirm"})).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button",{name:"Send"}));
  await waitFor(()=>expect(screen.getByRole("status")).toHaveTextContent('"workflow_reference_id":"doc"'));
  expect(screen.getByRole("status")).not.toHaveTextContent("workflow_confirm_plan_hash");
  expect(state.confirmSend).not.toHaveBeenCalled();
});

it("keeps explicit confirmation scoped to its send while an ordinary message is prepared concurrently", async () => {
  state.proposalReady = true;
  let release!: (value: boolean) => void;
  state.confirmSend.mockImplementationOnce(() => new Promise<boolean>((resolve) => { release = resolve; }));
  mount();
  fireEvent.click(await screen.findByRole("button", {name:"Use this plan"}));
  await waitFor(() => expect(state.confirmSend).toHaveBeenCalledOnce());
  fireEvent.click(screen.getByRole("button", {name:"Send"}));
  await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent('"workflow_reference_id":"doc"'));
  expect(screen.getByRole("status")).not.toHaveTextContent("workflow_confirm_plan_hash");
  await act(async () => { release(true); });
  await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent('"workflow_confirm_plan_hash":"plan"'));
});

it("edits the pinned template and previews current draft steps and deliverables from the composer", async () => {
  const base = documentSchema.parse(wire()).graph;
  const edited = {
    ...base,
    nodes: base.nodes.map(node => ({ ...node, title: "Updated review", deliverable: "Updated checklist" })),
  };
  mount(false, {
    projectId: "p", onWorkflowSaved: vi.fn(),
    templateDraft: { name: "Address book", graph: base, templateId: "template", templateRevision: 3,
      dirty: true, picker: false, expanded: false },
  });
  const edit = await screen.findByRole("button", { name: /Workflow: Address book.*v3/ });
  expect(screen.queryByRole("dialog")).toBeNull();
  fireEvent.click(edit);
  expect(screen.getByRole("dialog")).toHaveTextContent("Workflow editor");
  act(() => useWorkflowDraftStore.getState().setEditorDraft("ws:alice:new-chat:new", {
    name: "Edited address book", graph: edited, dirty: true, picker: false, expanded: false,
  }));
  fireEvent.click(screen.getByRole("button", { name: "Preview steps and deliverables" }));
  const preview = await screen.findByRole("dialog", { name: "Preview steps and deliverables" });
  expect(within(preview).getByText("First steps").nextElementSibling).toHaveTextContent("Updated review");
  expect(preview).toHaveTextContent("Updated checklist");
  expect(preview).not.toHaveTextContent("Address book");
});

it("makes the missing owners visible and opens the pinned plan on send without starting a chat", async () => {
  const base = documentSchema.parse(wire()).graph;
  mount(false, {
    projectId: "p", onWorkflowSaved: vi.fn(),
    templateDraft: {
      name: "Address book", graph: { ...base, nodes: base.nodes.map(n => ({ ...n, assignee: null })) },
      templateId: "template", templateRevision: 3, dirty: true, picker: false, expanded: false,
    },
  });
  expect(await screen.findByText(/Not attached.*1 unassigned/)).toBeVisible();
  expect(screen.getByRole("button", {name:"Finish and attach"})).toBeEnabled();
  fireEvent.click(screen.getByRole("button", {name:"Send"}));
  expect(await screen.findByRole("dialog")).toHaveTextContent("Workflow editor");
  expect(screen.getByRole("status")).toHaveTextContent("false");
  expect(state.confirmSend).not.toHaveBeenCalled();
});
