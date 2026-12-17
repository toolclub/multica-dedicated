import "../../test/workflow-i18n";
import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
const requests = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", async () => ({
  ...(await vi.importActual("@multica/core/api")),
  api: { requestJSON: requests },
}));
vi.mock("./workflow-canvas", async () => {
  const { LinkedIssueSummary } = await import("./linked-issue-summary");
  return {
    WorkflowCanvas: ({
      graph,
      onChange,
      expanded,
      onToggleExpanded,
      editHistory,
      readOnly,
      templatePanel,
    }: {
      graph: { nodes: { title: string; issueId?: string; assignee?: { id: string } | null }[] };
      onChange: (g: unknown) => void;
      expanded?: boolean;
      onToggleExpanded?: () => void;
      editHistory?: {canUndo:boolean;canRedo:boolean;undo:()=>void;redo:()=>void};
      readOnly?: boolean;
      templatePanel?: TemplatePanelOptions;
    }) => (
      <div>
        {templatePanel && <button onClick={() => void templatePanel.ensureTemplate().catch(() => {})}>Send to Mika</button>}
        {editHistory && !readOnly && <>
          <button disabled={!editHistory.canUndo} onClick={editHistory.undo}>Undo</button>
          <button disabled={!editHistory.canRedo} onClick={editHistory.redo}>Redo</button>
        </>}
        {onToggleExpanded && <button onClick={onToggleExpanded}>{expanded ? "Exit fullscreen" : "Fullscreen editor"}</button>}
        <span data-testid="node-title">{graph.nodes[0]?.title}</span>
        <span data-testid="node-assignees">
          {JSON.stringify(graph.nodes.map((node) => node.assignee ?? null))}
        </span>
        <LinkedIssueSummary wsId="ws" issueId={graph.nodes[0]?.issueId} />
        <button
          onClick={() =>
            onChange({
              ...graph,
              nodes: graph.nodes.map((n) => ({
                ...n,
                title: "Locally edited",
              })),
            })
          }
        >
          Edit node
        </button>
        <button onClick={() => onChange({
          ...graph,
          nodes: graph.nodes.map((node) => ({
            ...node,
            assignee: { type: "member", id: "confirmed-user" },
          })),
        })}>
          Confirm assignees
        </button>
      </div>
    ),
  };
});
import { ApiError } from "@multica/core/api";
import { setCurrentWorkspace } from "@multica/core/platform";
import {
  documentSchema,
  type WorkflowDocument,
  type TemplatePanelOptions,
  useWorkflowDraftStore,
} from "@multica/core/seeyon/workflows";
import { WorkflowDialog, type WorkflowEditorDraft } from "./workflow-dialog";
vi.mock("@multica/core/auth", () => ({ useAuthStore: (selector: (state: unknown) => unknown) => selector({ user: { id: "alice" } }) }));
const graph = {
  nodes: [
    {
      id: "n",
      title: "Published node",
      description: "Do work",
      assignee: { type: "member", id: "alice" },
      position: { x: 0, y: 0 },
    },
  ],
  edges: [],
};
const template = {
  id: "template",
  workspace_id: "ws",
  kind: "template",
  name: "Unpublished name",
  active_name: "Published template",
  graph: {
    ...graph,
    nodes: [{ ...graph.nodes[0], title: "Unpublished edit" }],
  },
  active_graph: graph,
  active_revision: 1,
  version: 2,
  published: true,
  created_at: "now",
  updated_at: "now",
};
const onClose = vi.fn(),
  onSaved = vi.fn();
it("undoes template replacement and clearing as whole draft edits, including title and template provenance",async()=>{
  const changes=vi.fn();
  const client=new QueryClient({defaultOptions:{queries:{retry:false}}});
  render(<QueryClientProvider client={client}><WorkflowDialog wsId="ws" onClose={vi.fn()} onSaved={vi.fn()} onDraftChange={changes}/></QueryClientProvider>);
  const recent=()=>changes.mock.calls.at(-1)![0] as WorkflowEditorDraft;
  const click=(label:string)=>fireEvent.click(screen.getByRole("button",{name:label}));
  await screen.findByRole("button",{name:"Published template"});
  click("Published template");
  expect(recent()).toMatchObject({name:"Published template",templateId:"template",templateRevision:template.active_revision});
  const chosen=recent();
  fireEvent.change(screen.getByLabelText("Workflow name"),{target:{value:"Directory rollout"}});
  click("Clear canvas");click("Replace canvas");
  expect(recent().graph.nodes).toHaveLength(0);
  expect(recent().templateId).toBeUndefined();
  click("Undo");
  expect(recent()).toMatchObject({name:"Directory rollout",graph:chosen.graph,templateId:"template",templateRevision:template.active_revision});
  click("Redo");
  expect(recent().graph.nodes).toHaveLength(0);
  click("Undo");click("Undo");click("Undo");
  expect(recent().graph.nodes).toHaveLength(0);
  expect(recent().dirty).toBe(false);
  expect(useWorkflowDraftStore.getState().editors["ws:alice:reference:new"]).toBeUndefined();
  expect(requests.mock.calls.some(([,init])=>init?.method && init.method!=="GET")).toBe(false);
});

function mount(document?: WorkflowDocument, templateMode = false) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <WorkflowDialog
        wsId="ws"
        document={document}
        template={templateMode}
        onClose={onClose}
        onSaved={onSaved}
      />
    </QueryClientProvider>,
  );
}
beforeEach(() => {
  useWorkflowDraftStore.setState({ references: {}, editors: {}, backups: {}, storageFailed: false });
  onClose.mockClear();
  onSaved.mockClear();
  requests
    .mockReset()
    .mockImplementation(async (path: string, init: RequestInit) => {
      if (path.endsWith("/execution")) return {state:"unconfirmed",version:0,plan_hash:"plan",nodes:[]};
      if (path.endsWith("/templates")) return [template];
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      return {
        ...template,
        id: "reference",
        kind: "reference",
        name: body.name ?? "Reference",
        graph: body.graph ?? graph,
        version: 3,
      };
    });
});

it("offers manual confirmation for an existing chat plan without rewriting its graph", async () => {
  const doc=documentSchema.parse({...template,kind:"reference",name:"Existing plan",active_name:"Existing plan",graph,active_graph:graph,chat_session_id:"chat",project_id:"project",proposal_ready:false});
  requests.mockImplementation(async(path:string)=>path.endsWith("/execution/confirm")?{state:"active",version:1,plan_hash:"plan",nodes:[]}:path.endsWith("/execution")?{state:"unconfirmed",version:0,plan_hash:"plan",nodes:[],allowed_actions:["confirm"]}:[]);
  mount(doc);
  const button=await screen.findByRole("button",{name:"Confirm this plan"});
  expect(button).toBeEnabled();
  fireEvent.click(button);
  await waitFor(()=>expect(requests).toHaveBeenCalledWith(expect.stringContaining("/execution/confirm"),expect.objectContaining({body:JSON.stringify({plan_hash:"plan"})})));
  expect(requests.mock.calls.some(([path])=>String(path).endsWith("/apply"))).toBe(false);
  expect(screen.getByTestId("node-title")).toHaveTextContent("Published node");
});

it("creates a draft only on first send, then reuses it for retries without publishing or closing", async () => {
  requests.mockImplementation(async (_path: string, init?: RequestInit) => ({
    ...template, ...JSON.parse(String(init?.body)), active_revision: null, active_graph: null, published: false, version: 1,
  }));
  mount(undefined, true);
  expect(screen.getByText("Draft")).toBeVisible();
  expect(screen.queryByText(/apply a complete workflow/i)).not.toBeInTheDocument();
  const send = screen.getByRole("button", { name: "Send to Mika" });
  expect(requests).not.toHaveBeenCalled();
  fireEvent.click(send);
  await waitFor(() => expect(onSaved).toHaveBeenCalledWith(expect.objectContaining({ kind: "template", id: "template" })));
  expect(requests).toHaveBeenCalledWith("/api/seeyon/workflows/templates", expect.objectContaining({method:"POST"}));
  expect(screen.getByRole("button", { name: "Send to Mika" })).toBe(send);
  fireEvent.click(send);
  expect(onClose).not.toHaveBeenCalled();
  expect(requests).toHaveBeenCalledTimes(1);
});

it.each(["current", "switched", "closed"])("only replaces the new-template URL while the source editor is current (%s)", async (mode) => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const replace = vi.fn();
  let finish!: () => void;
  requests.mockImplementationOnce(() => new Promise(resolve => {
    finish = () => resolve({ ...template, active_revision: null, active_graph: null, published: false, version: 1 });
  }));
  setCurrentWorkspace("source", "ws");
  const view = render(<QueryClientProvider client={client}>
    <WorkflowDialog wsId="ws" template onClose={onClose} onSaved={onSaved} onTemplateCreated={replace} />
  </QueryClientProvider>);
  try {
    fireEvent.click(screen.getByRole("button", { name: "Send to Mika" }));
    if (mode === "switched") setCurrentWorkspace("target", "other");
    if (mode === "closed") view.unmount();
    finish();
    await waitFor(() => expect(onSaved).toHaveBeenCalledTimes(1));
    expect(replace).toHaveBeenCalledTimes(mode === "current" ? 1 : 0);
  } finally {
    view.unmount();
    client.clear();
    setCurrentWorkspace(null, null);
  }
});

it("preserves the existing draft and sends manual changes to the same template before inviting Mika", async () => {
  requests.mockImplementation(async (_path: string, init: RequestInit) =>
    ({ ...template, ...JSON.parse(String(init.body)), version: 3 }));
  mount(documentSchema.parse(template), true);
  expect(screen.getByText("Published · v1")).toBeVisible();
  expect(screen.getByText("Unpublished changes")).toBeVisible();
  const send = screen.getByRole("button", { name: "Send to Mika" });
  fireEvent.click(send);
  expect(requests).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "Edit node" }));
  fireEvent.click(send);
  await waitFor(() => expect(onSaved).toHaveBeenCalledTimes(1));
  expect(requests).toHaveBeenCalledWith("/api/seeyon/workflows/templates/template", expect.objectContaining({
    method: "PATCH", body: expect.stringContaining("Locally edited"),
  }));
  expect(onClose).not.toHaveBeenCalled();
  expect(requests).toHaveBeenCalledTimes(1);
  expect(screen.getByRole("button", { name: "Send to Mika" })).toBe(send);
});

it("publishes a role template without requiring assignee confirmation", async () => {
  const unassigned = { ...graph, nodes: graph.nodes.map((n) => ({ ...n, assignee: null })) };
  requests.mockImplementation(async (path: string) => {
    if (path.endsWith("/templates")) return [];
    return { ...template, graph: unassigned, active_graph: unassigned, version: 3 };
  });
  mount(documentSchema.parse({ ...template, graph: unassigned }), true);
  fireEvent.click(await screen.findByRole("button", { name: "Publish" }));
  await waitFor(() => expect(requests).toHaveBeenCalledWith(
    "/api/seeyon/workflows/templates/template/publish",
    expect.objectContaining({ method: "POST" }),
  ));
  expect(onSaved).toHaveBeenCalled();
});

it("keeps an unapplied empty draft editable without requesting execution progress", async () => {
  mount(documentSchema.parse({...template,kind:"reference",active_revision:null,graph:{nodes:[],edges:[]},active_graph:null}));
  expect(screen.getByRole("button",{name:"Save draft"})).toBeEnabled();
  expect(screen.queryByText(/Workflow progress is unavailable/)).not.toBeInTheDocument();
  await waitFor(() => expect(requests.mock.calls.some(([path]) => String(path).endsWith("/execution"))).toBe(false));
});
describe("workflow external updates", () => {
  it.each([false, true])("keeps the dialog open across external graph updates with dirty=%s", async (dirty) => {
    const original = documentSchema.parse({ ...template, kind: "reference", version: 5 });
    const updated = documentSchema.parse({ ...template, kind: "reference", version: 7, name: "Updated externally", graph: { ...graph, nodes: [{ ...graph.nodes[0], title: "External node" }] } });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const surface = (document: WorkflowDocument) => <QueryClientProvider client={client}><WorkflowDialog wsId="ws" document={document} owner={{ issueId: "parent" }} onClose={onClose} onSaved={onSaved} /></QueryClientProvider>;
    const view = render(surface(original));
    const dialog = screen.getByRole("dialog");
    if (dirty) fireEvent.click(screen.getByText("Edit node"));
    view.rerender(surface(updated));
    await waitFor(() => expect(screen.getByTestId("node-title")).toHaveTextContent(dirty ? "Locally edited" : "External node"));
    expect(screen.getByRole("dialog")).toBe(dialog);
    if (dirty) {
      expect(screen.getByRole("alert")).toHaveTextContent("changed elsewhere");
    } else {
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      expect(screen.getByDisplayValue("Updated externally")).toBeInTheDocument();
    }
    expect(onClose).not.toHaveBeenCalled();
    expect(onSaved).not.toHaveBeenCalled();
  });
});

describe("workflow canvas dialog", () => {
  it("expands the canvas and node editor as one surface", () => {
    mount(documentSchema.parse({ ...template, kind: "reference" }));
    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveClass("!h-[94%]");
    fireEvent.click(screen.getByRole("button", { name: "Fullscreen editor" }));
    expect(dialog).toHaveClass("!h-full");
    expect(screen.getByTestId("node-title")).toHaveTextContent("Unpublished edit");
    fireEvent.click(screen.getByRole("button", { name: "Exit fullscreen" }));
    expect(dialog).toHaveClass("!h-[94%]");
  });
  it("returns to the editable draft before letting Escape close the editor", async () => {
    mount(documentSchema.parse({ ...template, kind: "reference" }));
    const input = screen.getByRole("textbox", {name:"Workflow name"});
    fireEvent.change(input, {target:{value:"Local draft"}});
    fireEvent.click(screen.getByRole("button", {name:"Fullscreen editor"}));
    fireEvent.keyDown(screen.getByRole("dialog"), {key:"Escape",code:"Escape"});
    await waitFor(()=> expect(screen.getByRole("dialog")).toHaveClass("!h-[94%]"));
    expect(input).toHaveValue("Local draft");
    expect(onClose).not.toHaveBeenCalled();
  });
  it("retains the edit buffer when saving succeeds but applying is rejected", async () => {
    requests.mockImplementation(async (path: string, init: RequestInit) => {
      if (path.endsWith("/templates")) return [template];
      if (path.endsWith("/apply")) throw new ApiError("workflow_version_conflict", 409, "Conflict", { error: "workflow_version_conflict" });
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      return { ...template, id: "reference", kind: "reference", graph: body.graph ?? graph, version: 3 };
    });
    mount();
    fireEvent.click(await screen.findByRole("button", { name: "Published template" }));
    fireEvent.click(screen.getByText("Confirm assignees"));
    fireEvent.change(screen.getByLabelText("Workflow project"), { target: { value: "project" } });
    fireEvent.click(screen.getByRole("button", { name: "Save and attach" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("changed elsewhere");
    const kept = useWorkflowDraftStore.getState().editors["ws:alice:reference:new"];
    expect(kept).toMatchObject({ documentId: "reference", baseVersion: 3, dirty: true });
    expect(kept?.graph.nodes[0]?.assignee?.id).toBe("confirmed-user");
  });
  it("keeps a restored buffer when the server changed and confirms before replacing it", async () => {
    useWorkflowDraftStore.getState().setEditorDraft("ws:alice:reference:template", {
      name: "Local name", graph: { ...graph, nodes: [{ ...graph.nodes[0]!, title: "Local change" }] },
      dirty: true, picker: false, expanded: false, documentId: "template", baseVersion: 1,
    });
    mount(documentSchema.parse({ ...template, kind: "reference" }));
    expect(screen.getByTestId("node-title")).toHaveTextContent("Local change");
    expect(await screen.findByRole("alert")).toHaveTextContent("changed elsewhere");
    fireEvent.click(screen.getByRole("button", { name: "Load latest" }));
    expect(screen.getByText("Your current edits will be kept in Draft backups before loading the latest version.")).toBeInTheDocument();
    expect(screen.getByTestId("node-title")).toHaveTextContent("Local change");
    const confirmation = screen.getByText("Your current edits will be kept in Draft backups before loading the latest version.").closest('[role="alert"]')!;
    fireEvent.click(within(confirmation as HTMLElement).getByRole("button", { name: "Load latest" }));
    await waitFor(() => expect(onSaved).toHaveBeenCalled());
    expect(useWorkflowDraftStore.getState().editors["ws:alice:reference:template"]).toBeUndefined();
  });
  it("requires confirmation to clear a cached canvas", async () => {
    mount();
    fireEvent.click(await screen.findByRole("button", { name: "Published template" }));
    fireEvent.click(screen.getByRole("button", { name: "Clear canvas" }));
    expect(screen.getByTestId("node-title")).toHaveTextContent("Published node");
    expect(useWorkflowDraftStore.getState().editors["ws:alice:reference:new"]).toBeDefined();
    fireEvent.click(screen.getByRole("button", { name: "Replace canvas" }));
    expect(screen.getByTestId("node-title")).toBeEmptyDOMElement();
    expect(useWorkflowDraftStore.getState().editors["ws:alice:reference:new"]).toBeUndefined();
  });
  it("keeps edits after closing and restores confirmed assignees without reloading the template", async () => {
    const first = mount();
    fireEvent.click(await screen.findByRole("button", { name: "Published template" }));
    fireEvent.click(screen.getByText("Confirm assignees"));
    fireEvent.click(screen.getByText("Edit node"));
    fireEvent.change(screen.getByLabelText("Workflow name"), { target: { value: "Personal plan" } });
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(onClose).toHaveBeenCalled();
    first.unmount();
    mount();
    expect(screen.getByTestId("node-title")).toHaveTextContent("Locally edited");
    expect(screen.getByTestId("node-assignees")).toHaveTextContent("confirmed-user");
    expect(screen.getByLabelText("Workflow name")).toHaveValue("Personal plan");
    expect(await screen.findByText(/Recovered draft/)).toBeInTheDocument();
  });
  it("clears every template assignee and requires a new choice before attaching", async () => {
    const templateGraph = {
      ...graph,
      nodes: ["member", "agent", "squad"].map((type, index) => ({
        ...graph.nodes[0],
        id: `node-${index}`,
        assignee: { type, id: `old-${type}` },
      })),
    };
    requests.mockImplementation(async (path: string, init: RequestInit) => {
      if (path.endsWith("/templates")) return [{ ...template, active_graph: templateGraph }];
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      return { ...template, id: "reference", kind: "reference", graph: body.graph ?? templateGraph, version: 3 };
    });
    mount();
    fireEvent.click(await screen.findByRole("button", { name: "Published template" }));
    expect(screen.getByTestId("node-assignees")).toHaveTextContent("[null,null,null]");
    fireEvent.change(screen.getByLabelText("Workflow project"), { target: { value: "project" } });
    fireEvent.click(screen.getByRole("button", { name: "Save and attach" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Complete");
    expect(requests.mock.calls.some(([path]) => String(path).endsWith("/references"))).toBe(false);
    fireEvent.click(screen.getByText("Confirm assignees"));
    fireEvent.click(screen.getByRole("button", { name: "Save and attach" }));
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    const create = requests.mock.calls.find(([path, init]) => path.endsWith("/references") && init.method === "POST");
    expect(JSON.parse(create![1].body).graph.nodes.every((node: {assignee: {id: string}}) => node.assignee.id === "confirmed-user")).toBe(true);
  });
  it("opens canvas first and loads published content rather than the template draft", async () => {
    mount();
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    fireEvent.click(
      await screen.findByRole("button", { name: "Published template" }),
    );
    expect(screen.getByTestId("node-title")).toHaveTextContent(
      "Published node",
    );
    expect(screen.getByLabelText("Workflow name")).toHaveValue(
      "Published template",
    );
  });
  it("retains edits and offers another published template after the selected one is withdrawn", async () => {
    requests.mockImplementation(async (path: string) => {
      if (path.endsWith("/templates")) return [template];
      throw new ApiError("withdrawn", 404, "Not found", {code:"published_template_not_found"});
    });
    mount();
    fireEvent.click(await screen.findByRole("button", {name:"Published template"}));
    fireEvent.click(screen.getByText("Edit node"));
    fireEvent.click(screen.getByRole("button", {name:"Save draft"}));
    expect(await screen.findByRole("alert")).toHaveTextContent("Choose a published template");
    expect(screen.getByTestId("node-title")).toHaveTextContent("Locally edited");
    expect(onSaved).not.toHaveBeenCalled();
  });
  it("saves edits made after loading a template without executing or applying a draft", async () => {
    mount();
    fireEvent.click(
      await screen.findByRole("button", { name: "Published template" }),
    );
    fireEvent.click(screen.getByText("Edit node"));
    fireEvent.click(screen.getByRole("button", { name: "Save draft" }));
    await waitFor(() => expect(onSaved).toHaveBeenCalled());
    const create = requests.mock.calls.find(
      ([path, init]) => path.endsWith("/references") && init.method === "POST",
    );
    expect(JSON.parse(create![1].body)).toMatchObject({
      template_id: "template",
      template_revision: 1,
      graph: { nodes: [{ title: "Locally edited" }] },
    });
    expect(
      requests.mock.calls.some(([path]) => String(path).endsWith("/apply")),
    ).toBe(false);
  });
  it("blocks incomplete apply and keeps the editor open", async () => {
    mount();
    fireEvent.change(screen.getByLabelText("Workflow project"), { target: { value: "project" } });
    fireEvent.click(screen.getByRole("button", { name: "Save and attach" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Complete");
    expect(onClose).not.toHaveBeenCalled();
    expect(
      requests.mock.calls.some(([path]) =>
        String(path).endsWith("/references"),
      ),
    ).toBe(false);
  });
  it("requires confirmation before replacing a nonempty canvas", async () => {
    mount();
    fireEvent.click(
      await screen.findByRole("button", { name: "Published template" }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Choose a template" }));
    fireEvent.click(screen.getByRole("button", { name: "Start from scratch" }));
    expect(screen.getByTestId("node-title")).toHaveTextContent(
      "Published node",
    );
    fireEvent.click(screen.getByRole("button", { name: "Replace canvas" }));
    expect(screen.getByTestId("node-title")).toBeEmptyDOMElement();
  });
  it("retains local edits after a concurrent-save conflict", async () => {
    requests.mockImplementation(async (path: string) => {
      if (path.endsWith("/execution")) return {state:"unconfirmed",version:0,plan_hash:"plan",nodes:[]};
      throw new ApiError("workflow_version_conflict", 409, "Conflict", {
        error: "workflow_version_conflict",
      });
    });
    mount(documentSchema.parse({ ...template, kind: "reference" }));
    fireEvent.click(screen.getByText("Edit node"));
    fireEvent.click(screen.getByRole("button", { name: "Save draft" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "changed elsewhere",
    );
    expect(screen.getByTestId("node-title")).toHaveTextContent(
      "Locally edited",
    );
    expect(onClose).not.toHaveBeenCalled();
    expect(onSaved).not.toHaveBeenCalled();
    expect(within(screen.getByRole("alert")).getByRole("button", { name: "Load latest" })).toBeVisible();
  });
  it("keeps edits and retries saving after a related resource is busy", async () => {
    let saves = 0;
    requests.mockImplementation(async (path: string, init: RequestInit) => {
      if (path.endsWith("/execution")) return { state: "unconfirmed", version: 0, plan_hash: "plan", nodes: [] };
      if (init?.method === "PATCH") {
        saves++;
        if (saves === 1) throw new ApiError("Resource busy", 409, "Conflict", {
          error: "A related resource is busy",
          code: "workflow_resource_busy",
        });
        return { ...template, kind: "reference", ...JSON.parse(String(init.body)), version: 3 };
      }
      return [];
    });
    mount(documentSchema.parse({ ...template, kind: "reference" }));
    fireEvent.change(screen.getByLabelText("Workflow name"), { target: { value: "My retained plan" } });
    fireEvent.click(screen.getByText("Edit node"));
    fireEvent.click(screen.getByRole("button", { name: "Save draft" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("A related task or plan is being changed. Try again shortly.");
    expect(within(screen.getByRole("alert")).queryByRole("button", { name: "Load latest" })).not.toBeInTheDocument();
    expect(screen.getByLabelText("Workflow name")).toHaveValue("My retained plan");
    expect(screen.getByTestId("node-title")).toHaveTextContent("Locally edited");
    expect(onSaved).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Save draft" }));
    await waitFor(() => expect(onSaved).toHaveBeenCalledWith(expect.objectContaining({ name: "My retained plan" })));
    expect(saves).toBe(2);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.getByTestId("node-title")).toHaveTextContent("Locally edited");
    expect(onClose).not.toHaveBeenCalled();
  });
  it.each([
    ["workflow_project_mismatch", "The issue must use the workflow's project."],
    ["workflow_operation_in_progress", "Another coordination change is being applied"],
    ["workflow_released_node_affected", "This server version cannot apply changes"],
    ["workflow_already_bound", "Could not save"],
  ])("does not offer version reload for business conflict %s", async (code, message) => {
    requests.mockImplementation(async (path: string) => {
      if (path.endsWith("/execution")) return { state: "unconfirmed", version: 0, plan_hash: "plan", nodes: [] };
      throw new ApiError(code, 409, "Conflict", { code });
    });
    mount(documentSchema.parse({ ...template, kind: "reference" }));
    fireEvent.click(screen.getByText("Edit node"));
    fireEvent.click(screen.getByRole("button", { name: "Save draft" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(message);
    expect(within(screen.getByRole("alert")).queryByRole("button", { name: "Load latest" })).not.toBeInTheDocument();
    expect(screen.getByTestId("node-title")).toHaveTextContent("Locally edited");
    expect(onSaved).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
  });
  it("preserves unsaved edits when a responsive chat surface remounts the dialog", async () => {
    function ResponsiveHarness() {
      const [compact, setCompact] = useState(false);
      const [draft, setDraft] = useState<WorkflowEditorDraft>();
      return (
        <>
          <button onClick={() => setCompact((value) => !value)}>
            Resize chat
          </button>
          <div key={String(compact)}>
            <WorkflowDialog
              wsId="ws"
              initialDraft={draft}
              onDraftChange={setDraft}
              onClose={onClose}
              onSaved={onSaved}
            />
          </div>
        </>
      );
    }
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={qc}>
        <ResponsiveHarness />
      </QueryClientProvider>,
    );
    fireEvent.click(
      await screen.findByRole("button", { name: "Published template" }),
    );
    fireEvent.click(screen.getByText("Edit node"));
    fireEvent.click(screen.getByText("Resize chat"));
    expect(screen.getByTestId("node-title")).toHaveTextContent(
      "Locally edited",
    );
    expect(screen.getByLabelText("Workflow name")).toHaveValue(
      "Published template",
    );
    expect(screen.getByText("Unsaved changes")).toBeInTheDocument();
  });
  it("loads a completed template as an undispatched plan without retaining old issue links", async () => {
    const completedGraph = {
      ...graph,
      nodes: [{ ...graph.nodes[0], issue_id: "old-conversation-issue" }],
    };
    requests.mockImplementation(async (path: string, init: RequestInit) => {
      if (path.endsWith("/templates"))
        return [{ ...template, active_graph: completedGraph }];
      const body = JSON.parse(String(init.body));
      return {
        ...template,
        kind: "reference",
        id: "fresh-reference",
        name: body.name,
        graph: body.graph,
      };
    });
    mount();
    fireEvent.click(
      await screen.findByRole("button", { name: "Published template" }),
    );
    expect(screen.getByText("Not dispatched")).toBeInTheDocument();
    expect(
      screen.queryByText("old-conversation-issue"),
    ).not.toBeInTheDocument();
    expect(completedGraph.nodes[0]?.issue_id).toBe("old-conversation-issue");
    fireEvent.click(screen.getByRole("button", { name: "Save draft" }));
    await waitFor(() => expect(onSaved).toHaveBeenCalled());
    const create = requests.mock.calls.find(
      ([path, init]) => path.endsWith("/references") && init.method === "POST",
    );
    expect(
      JSON.parse(String(create?.[1]?.body)).graph.nodes[0],
    ).not.toHaveProperty("issue_id");
  });
});


it("confirms historical restore, preserves a recoverable draft, and can recover it after reopening", async () => {
  const revision = { document_id: "template", revision: 1, name: "Historic", graph, text: "Plan", created_at: "now" };
  requests.mockResolvedValue([revision]);
  const document = documentSchema.parse({ ...template, kind: "reference", graph });
  const view = mount(document);
  fireEvent.click(screen.getByText("Edit node"));
  fireEvent.click(screen.getByRole("button", { name: "Versions" }));
  fireEvent.click(await screen.findByRole("button", { name: "Version 1" }));
  fireEvent.click(screen.getByRole("button", { name: /^Restore$/ }));
  const confirmation = await screen.findByRole("alertdialog");
  expect(confirmation).toHaveTextContent("7 days");
  fireEvent.click(within(confirmation).getByRole("button", { name: "Cancel" }));
  expect(useWorkflowDraftStore.getState().backups).toEqual({});
  fireEvent.click(screen.getByRole("button", { name: /^Restore$/ }));
  fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Keep draft and restore" }));
  expect(screen.getByTestId("node-title")).toHaveTextContent("Published node");
  expect(useWorkflowDraftStore.getState().backups["ws:alice:reference:template"]?.[0]?.draft.graph.nodes[0]?.title).toBe("Locally edited");
  view.unmount();
  mount(document);
  fireEvent.click(screen.getByText(/Draft backups/));
  fireEvent.click(screen.getByRole("button", { name: /Recover draft:/ }));
  fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Keep draft and restore" }));
  expect(screen.getByTestId("node-title")).toHaveTextContent("Locally edited");
  expect(useWorkflowDraftStore.getState().backups["ws:alice:reference:template"]).toHaveLength(2);
});

it("does not replace the canvas when protecting the draft fails", async () => {
  requests.mockResolvedValue([{ document_id: "template", revision: 1, name: "Historic", graph, text: "Plan", created_at: "now" }]);
  mount(documentSchema.parse({ ...template, kind: "reference", graph }));
  fireEvent.click(screen.getByText("Edit node"));
  fireEvent.click(screen.getByRole("button", { name: "Versions" }));
  fireEvent.click(await screen.findByRole("button", { name: "Version 1" }));
  fireEvent.click(screen.getByRole("button", { name: /^Restore$/ }));
  const backup = useWorkflowDraftStore.getState().backupEditorDraft;
  useWorkflowDraftStore.setState({ backupEditorDraft: () => false });
  try {
    fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Keep draft and restore" }));
    expect(within(screen.getByRole("alertdialog")).getByRole("alert")).toHaveTextContent("has not been replaced");
    expect(useWorkflowDraftStore.getState().editors["ws:alice:reference:template"]?.graph.nodes[0]?.title).toBe("Locally edited");
  } finally { useWorkflowDraftStore.setState({ backupEditorDraft: backup }); }
});

it("clears the durable buffer when applying closes a subscribed attachment", async () => {
  let wire = { ...template, id: "reference", kind: "reference", graph, name: "Plan", active_name: "Plan", version: 4, active_revision: 4 };
  requests.mockImplementation(async (_path: string, init: RequestInit) => {
    const body = init?.body ? JSON.parse(String(init.body)) : {};
    wire = { ...wire, name: body.name ?? wire.name, graph: body.graph ?? wire.graph, version: wire.version + 1, active_revision: wire.version + 1 };
    return wire;
  });
  function Harness() {
    const [open, setOpen] = useState(true);
    const [document, setDocument] = useState(documentSchema.parse(wire));
    const cached = useWorkflowDraftStore((state) => state.editors["scope"]);
    return <>
      <span data-testid="cache">{cached ? "dirty" : "clean"}</span>
      {open && <WorkflowDialog wsId="ws" document={document} draftScope="scope" onSaved={setDocument} onClose={() => setOpen(false)} />}
    </>;
  }
  render(<QueryClientProvider client={new QueryClient()}><Harness /></QueryClientProvider>);
  fireEvent.click(screen.getByText("Edit node"));
  fireEvent.click(screen.getByRole("button", { name: "Save and attach" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  expect(screen.getByTestId("cache")).toHaveTextContent("clean");
  expect(useWorkflowDraftStore.getState().editors.scope).toBeUndefined();
});

vi.mock("../../projects/components/project-picker", () => ({
  ProjectPicker: ({ projectId, disabled, onUpdate }: { projectId: string | null; disabled: boolean; onUpdate: (update: {project_id: string}) => void }) =>
    <select aria-label="Workflow project" value={projectId ?? ""} disabled={disabled} onChange={(event) => onUpdate({project_id: event.target.value})}>
      <option value="">No project</option><option value="project">Delivery project</option>
    </select>,
}));

it("persists the chosen project across closing and sends it with the draft", async () => {
  const document = documentSchema.parse({ ...template, kind: "reference", graph });
  const view = mount(document);
  fireEvent.change(screen.getByLabelText("Workflow project"), {target:{value:"project"}});
  expect(useWorkflowDraftStore.getState().editors["ws:alice:reference:template"]?.projectId).toBe("project");
  view.unmount();
  mount(document);
  expect(screen.getByLabelText("Workflow project")).toHaveValue("project");
  fireEvent.click(screen.getByRole("button",{name:"Save draft"}));
  await waitFor(()=>expect(requests).toHaveBeenCalledWith(expect.stringContaining("/references/template"),expect.objectContaining({method:"PATCH",body:expect.stringContaining('"project_id":"project"')})));
});
it("shows the frozen project and disables changing it after parent binding", () => {
  mount(documentSchema.parse({...template,kind:"reference",project_id:"project",project_locked:true}));
  expect(screen.getByLabelText("Workflow project")).toBeDisabled();
  expect(screen.getByText("Project locked after workflow start")).toBeInTheDocument();
});


it("blocks an otherwise complete new workflow until a project is selected", async () => {
  mount();
  fireEvent.click(await screen.findByRole("button", { name: "Published template" }));
  fireEvent.click(screen.getByText("Confirm assignees"));
  fireEvent.click(screen.getByRole("button", { name: "Save and attach" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Choose a project");
  expect(screen.getByText("Project *")).toHaveClass("text-destructive");
  expect(requests.mock.calls.some(([path]) => String(path).endsWith("/references"))).toBe(false);
  expect(onClose).not.toHaveBeenCalled();
});

it("keeps branch and version notes in the editor draft and API graph", async () => {
  const note = "Target branch release/1.4; version v1.4.2";
  const first = mount();
  fireEvent.click(await screen.findByRole("button", { name: "Published template" }));
  fireEvent.click(screen.getByText("Additional workflow details"));
  fireEvent.change(screen.getByLabelText("Additional workflow details"), { target: { value: note } });
  fireEvent.change(screen.getByLabelText("Workflow project"), { target: { value: "project" } });
  fireEvent.click(screen.getByRole("button", { name: "Close" }));
  first.unmount();
  mount();
  expect(screen.getByText("Additional workflow details").closest("summary")).toHaveTextContent(note);
  fireEvent.click(screen.getByText("Additional workflow details"));
  expect(screen.getByLabelText("Additional workflow details")).toHaveValue(note);
  fireEvent.click(screen.getByRole("button", { name: "Save draft" }));
  await waitFor(() => {
    const create = requests.mock.calls.find(([path, init]) => path.endsWith("/references") && init.method === "POST");
    expect(JSON.parse(create![1].body).graph.description).toBe(note);
  });
});

it("does not show current delivery notes in an older snapshot without notes", () => {
  const document = documentSchema.parse({ ...template, kind: "reference", graph: { ...graph, description: "Current branch release/2" } });
  render(<QueryClientProvider client={new QueryClient()}>
    <WorkflowDialog wsId="ws" document={document} initialSnapshot={{ documentId: "template", revision: 1, name: "Old plan", graph, text: "Old plan", createdAt: "now", createdBy: "alice" }} onClose={onClose} onSaved={onSaved} />
  </QueryClientProvider>);
  fireEvent.click(screen.getByText("Additional workflow details"));
  expect(screen.getByLabelText("Additional workflow details")).toHaveValue("");
  expect(screen.queryByText("Current branch release/2")).not.toBeInTheDocument();
});

it("allows refresh after flushing a dirty draft successfully", () => {
  mount(documentSchema.parse({...template,kind:"reference"}));
  fireEvent.change(screen.getByLabelText("Workflow name"),{target:{value:"Unsaved local change"}});
  const event=new Event("beforeunload",{cancelable:true});
  const preventDefault=vi.spyOn(event,"preventDefault");
  fireEvent(window,event);
  expect(preventDefault).not.toHaveBeenCalled();
  expect(event.defaultPrevented).toBe(false);
  expect(useWorkflowDraftStore.getState().editors["ws:alice:reference:template"]?.name).toBe("Unsaved local change");
});

it("blocks refresh only when flushing the dirty draft fails", () => {
  mount(documentSchema.parse({...template,kind:"reference"}));
  fireEvent.change(screen.getByLabelText("Workflow name"),{target:{value:"Unpersisted local change"}});
  const write=useWorkflowDraftStore.getState().setEditorDraft;
  useWorkflowDraftStore.setState({setEditorDraft:()=>false});
  try {
    const event=new Event("beforeunload",{cancelable:true});
    const preventDefault=vi.spyOn(event,"preventDefault");
    fireEvent(window,event);
    expect(preventDefault).toHaveBeenCalledOnce();
    expect(event.defaultPrevented).toBe(true);
  } finally {useWorkflowDraftStore.setState({setEditorDraft:write});}
});

it("keeps local caching quiet while the debounced write is confirmed", async () => {
  mount(documentSchema.parse({...template,kind:"reference"}));
  fireEvent.change(screen.getByLabelText("Workflow name"),{target:{value:"Debounced local change"}});
  expect(screen.queryByText("Saving...")).not.toBeInTheDocument();
  expect(screen.queryByText(/Draft kept on this device/)).not.toBeInTheDocument();
  expect(await screen.findByText(/Draft kept on this device/)).toBeInTheDocument();
});

it("locks the project after confirmation even before a parent issue is created", async()=>{
  requests.mockImplementation(async(path:string)=>path.endsWith("/execution") ? {state:"paused",version:1,plan_hash:"plan",nodes:[],blocker:"workflow_parent_missing"} : []);
  mount(documentSchema.parse({...template,kind:"reference",project_id:"project",project_locked:false}));
  await waitFor(()=>expect(screen.getByLabelText("Workflow project")).toBeDisabled());
  expect(screen.getByLabelText("Workflow project")).toHaveValue("project");
  expect(screen.getByText("Project locked after workflow start")).toBeInTheDocument();
});

it("retains the confirmed project while recovering a historical draft with another project",async()=>{
  useWorkflowDraftStore.getState().backupEditorDraft("ws:alice:reference:template",{name:"Other project draft",graph,projectId:"other-project",dirty:true,picker:false,expanded:false});
  requests.mockImplementation(async(path:string)=>path.endsWith("/execution") ? {state:"paused",version:1,plan_hash:"plan",nodes:[]} : []);
  mount(documentSchema.parse({...template,kind:"reference",project_id:"project",project_locked:false}));
  await waitFor(()=>expect(screen.getByLabelText("Workflow project")).toBeDisabled());
  fireEvent.click(screen.getByText(/Draft backups/));
  fireEvent.click(screen.getByRole("button",{name:/Recover draft: Other project draft/}));
  fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button",{name:"Keep draft and restore"}));
  expect(screen.getByLabelText("Workflow name")).toHaveValue("Other project draft");
  expect(screen.getByLabelText("Workflow project")).toHaveValue("project");
  expect(useWorkflowDraftStore.getState().editors["ws:alice:reference:template"]?.projectId).toBe("project");
});

it("keeps a disabled feature's graph read-only while allowing existing execution controls",async()=>{
  const document=documentSchema.parse({...template,kind:"reference",project_id:"project"});
  requests.mockImplementation(async(path:string)=>path.endsWith("/execution") || path.endsWith("/pause") ? {state:"active",version:1,plan_hash:"plan",allowed_actions:["pause"],nodes:[]} : []);
  render(<QueryClientProvider client={new QueryClient({defaultOptions:{queries:{retry:false}}})}><WorkflowDialog wsId="ws" document={document} readOnly executionReadOnly={false} onClose={vi.fn()} onSaved={vi.fn()}/></QueryClientProvider>);
  expect(screen.getByLabelText("Workflow name")).toBeDisabled();
  expect(screen.getByLabelText("Workflow project")).toBeDisabled();
  fireEvent.click(await screen.findByRole("button",{name:"Pause coordination"}));
  await waitFor(()=>expect(requests.mock.calls.some(([path])=>path.endsWith("/pause"))).toBe(true));
  expect(screen.queryByRole("button",{name:"Save changes"})).not.toBeInTheDocument();
});

it("preserves the last debounced edit when an open editor becomes read-only",()=>{
  const document=documentSchema.parse({...template,kind:"reference"});
  const client=new QueryClient({defaultOptions:{queries:{retry:false}}});
  const close=vi.fn();
  const view=(readOnly:boolean)=><QueryClientProvider client={client}><WorkflowDialog wsId="ws" document={document} readOnly={readOnly} executionReadOnly={false} onClose={close} onSaved={vi.fn()}/></QueryClientProvider>;
  const mounted=render(view(false));
  fireEvent.change(screen.getByLabelText("Workflow name"),{target:{value:"Already dirty"}});
  fireEvent.change(screen.getByLabelText("Workflow name"),{target:{value:"Last 300ms edit"}});
  mounted.rerender(view(true));
  expect(screen.getByLabelText("Workflow name")).toBeDisabled();
  fireEvent.click(screen.getByRole("button",{name:"Close"}));
  expect(close).toHaveBeenCalledOnce();
  mounted.unmount();
  useWorkflowDraftStore.setState({editors:{}});
  useWorkflowDraftStore.persist.rehydrate();
  expect(useWorkflowDraftStore.getState().editors["ws:alice:reference:template"]?.name).toBe("Last 300ms edit");
});
