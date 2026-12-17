// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, ApiClient, setApiInstance } from "../../api";
import { workflowFailure } from "./errors";
import { workflowApi } from "./api";
import { documentSchema, graphToWire, workflowExecutionSchema } from "./schema";
import { pendingCredentialConfirmation, settleCredentialConfirmation } from "../sharing/credential-confirmation";
const wireGraph = {
  nodes: [
    {
      id: "n",
      title: "Review",
      description: "Check the result",
      assignee: { type: "member", id: "person" },
      issue_id: "issue",
      requires_confirmation: true,
    },
  ],
  edges: [],
};
const wire = {
  id: "doc",
  workspace_id: "ws",
  kind: "reference",
  name: "Plan",
  version: 1,
  graph: wireGraph,
  created_at: "now",
  updated_at: "now",
};
beforeEach(() => {
  vi.restoreAllMocks();
  setApiInstance(new ApiClient("http://example.test"));
});
const executionWire = { state: "active", version: 2, plan_hash: "plan-hash", nodes: [{ node_id: "n", round: 1, state: "review", issue_id: "issue" }], issue_facts: [{ id: "issue", status: "in_review", revision: 3 }] };
describe("workflow execution boundary", () => {
  it("keeps older executions readable and separates member and agent decisions", () => {
    expect(workflowExecutionSchema.parse(executionWire).participation).toBeUndefined();
    const row = { node_id: "review", member_accepts: 1, member_reworks: 2, agent_accepts: 3, agent_reworks: 0 };
    expect(workflowExecutionSchema.parse({...executionWire, participation:[row]}).participation).toEqual([
      {nodeId:"review", memberAccepts:1, memberReworks:2, agentAccepts:3, agentReworks:0},
    ]);
    expect(workflowExecutionSchema.parse({...executionWire, participation:[{}]}).participation).toBeUndefined();
  });
  it("keeps an unknown downstream rework effect distinct from an unstarted round", () => {
    for (const value of [false, true, undefined, "false"]) {
      const result = workflowExecutionSchema.parse({...executionWire, nodes:[
        {...executionWire.nodes[0], rework_restarts_round: value},
      ]});
      expect(result.nodes[0]?.reworkRestartsRound).toBe(typeof value === "boolean" ? value : undefined);
    }
  });
  it("keeps the start of the review on task updates without inventing missing timestamps", () => {
    const facts = workflowExecutionSchema.parse({...executionWire, issue_facts:[
      {id:"a", status:"in_review", in_review_at:"2026-12-01T01:02:03+08:00"},
      {id:"b", status:"in_review", in_review_at:"not a date"},
      {id:"c", status:"in_review"},
    ]}).issueFacts;
    expect(facts.map(f => f.inReviewAt)).toEqual(["2026-12-01T01:02:03+08:00", undefined, undefined]);
  });
  it("normalizes optional pending-plan fields without changing older responses", () => {
    expect(workflowExecutionSchema.parse(executionWire)).toMatchObject({planUpdatePending:false,pendingRevision:undefined});
    expect(workflowExecutionSchema.parse({...executionWire,plan_update_pending:true,pending_revision:7})).toMatchObject({planUpdatePending:true,pendingRevision:7});
  });
  it.each([{plan_update_pending:"yes"},{plan_update_pending:null},{pending_revision:"7"},{pending_revision:0},{pending_revision:1.5}])("rejects malformed pending-plan reads and action receipts: %j",async(patch)=>{
    vi.spyOn(ApiClient.prototype,"requestJSON").mockResolvedValue({...executionWire,...patch});
    await expect(workflowApi.execution("doc")).rejects.toThrow("Invalid workflow execution response");
    await expect(workflowApi.executionAction("doc","rework",{version:2,nodeId:"n",reason:"Correct the contract"})).rejects.toThrow("Invalid workflow execution response");
  });
  it("reuses credential-sharing consent before confirming a workflow", async () => {
    const request = vi.spyOn(ApiClient.prototype, "requestJSON")
      .mockRejectedValueOnce(new ApiError("consent required", 409, "", {code:"credential_sharing_confirmation_required",names:["TOKEN"]}))
      .mockResolvedValueOnce(executionWire);
    const pending = workflowApi.executionAction("doc", "confirm", {planHash:"plan-hash"});
    await vi.waitFor(() => expect(pendingCredentialConfirmation()?.names).toEqual(["TOKEN"]));
    settleCredentialConfirmation(true);
    await pending;
    expect(request).toHaveBeenLastCalledWith("/api/seeyon/workflows/references/doc/execution/confirm", expect.objectContaining({headers:{"X-Confirm-Credential-Sharing":"1"}}));
  });
  it("keeps authorization recovery optional for older servers", () => {
    expect(workflowExecutionSchema.parse(executionWire)).toMatchObject({credentialSharingConfirmed:false,authorizationRequired:false});
    expect(workflowExecutionSchema.parse({...executionWire,credential_sharing_confirmed:true,authorization_required:true})).toMatchObject({credentialSharingConfirmed:true,authorizationRequired:true});
    expect(workflowExecutionSchema.safeParse({...executionWire,authorization_required:"yes"}).success).toBe(false);
  });
  it("supplements execution authorization through the existing consent flow", async () => {
    const request = vi.spyOn(ApiClient.prototype, "requestJSON")
      .mockRejectedValueOnce(new ApiError("consent required",409,"",{code:"credential_sharing_confirmation_required",names:["TOKEN"]}))
      .mockResolvedValueOnce({...executionWire,credential_sharing_confirmed:true});
    const pending=workflowApi.executionAction("doc","confirm",{planHash:"plan-hash",authorizeExecution:true});
    await vi.waitFor(()=>expect(pendingCredentialConfirmation()?.names).toEqual(["TOKEN"]));
    settleCredentialConfirmation(true);
    expect(await pending).toMatchObject({credentialSharingConfirmed:true});
    expect(request).toHaveBeenLastCalledWith("/api/seeyon/workflows/references/doc/execution/confirm",expect.objectContaining({body:JSON.stringify({plan_hash:"plan-hash",authorize_execution:true}),headers:{"X-Confirm-Credential-Sharing":"1"}}));
  });
  it("normalizes pending-run recovery observations and rejects malformed detail arrays",()=>{
    expect(workflowExecutionSchema.parse(executionWire).waitingRuns).toEqual([]);
    expect(workflowExecutionSchema.parse({...executionWire,waiting_runs:null}).waitingRuns).toEqual([]);
    expect(workflowExecutionSchema.parse({...executionWire,waiting_runs:[{task_id:"task",node_id:"n",runtime_label:"Shared runtime",waiting_since:"2026-11-12T12:00:00Z"}]}).waitingRuns[0]).toMatchObject({taskId:"task",nodeId:"n",runtimeLabel:"Shared runtime",issueId:null,waitingSince:"2026-11-12T12:00:00Z"});
    for(const waiting_runs of ["bad",[{}],[{task_id:"run",runtime_label:42}]]) expect(workflowExecutionSchema.safeParse({...executionWire,waiting_runs}).success).toBe(false);
  });
  it("preserves observed node round and dispatch epoch in commands",async()=>{
    const request=vi.spyOn(ApiClient.prototype,"requestJSON").mockResolvedValue(executionWire);
    await workflowApi.executionAction("doc","rework",{version:2,nodeId:"n",round:3,dispatchEpoch:4,reason:"Use corrected inputs"});
    expect(request).toHaveBeenLastCalledWith(expect.stringContaining("/execution/rework"),expect.objectContaining({body:JSON.stringify({version:2,round:3,reason:"Use corrected inputs",node_id:"n",dispatch_epoch:4})}));
  });
  it("preserves an empty preview and the server's reduced scope receipt", async () => {
    const request = vi.spyOn(ApiClient.prototype, "requestJSON").mockResolvedValue({
      ...executionWire, rework_scope_reduced: true,
    });
    const reply = await workflowApi.executionAction("doc", "rework", {nodeId:"n", observedDownstreamIds:[]});
    expect(JSON.parse(String(request.mock.calls[0]?.[1]?.body))).toEqual({node_id:"n", observed_downstream_ids:[]});
    expect(reply.reworkScopeReduced).toBe(true);
    expect(workflowExecutionSchema.parse(executionWire).reworkScopeReduced).toBeUndefined();
    expect(workflowExecutionSchema.parse({...executionWire,rework_scope_reduced:"no"}).reworkScopeReduced).toBeUndefined();
  });
  it("sends an explicit node-only rework separately from the default scope", async () => {
    const request = vi.spyOn(ApiClient.prototype, "requestJSON").mockResolvedValue(executionWire);
    await workflowApi.executionAction("doc", "rework", {nodeId:"n", nodeOnly:true, round:3, reason:"Fix one typo"});
    expect(JSON.parse(String(request.mock.calls[0]?.[1]?.body))).toEqual({
      node_id:"n", node_only:true, round:3, reason:"Fix one typo",
    });
  });
  it("only enables scoped rework on explicit support and ignores malformed retained rounds", async () => {
    const request = vi.spyOn(ApiClient.prototype, "requestJSON");
    for (const value of [true, false, "true", undefined, 1]) {
      request.mockResolvedValue({enabled:true, supports_node_only_rework:value});
      expect((await workflowApi.config()).supports_node_only_rework).toBe(typeof value === "boolean" ? value : undefined);
    }
    for (const value of [2, 0, "2", undefined, -1, 1.5]) {
      const {nodes} = workflowExecutionSchema.parse({...executionWire, nodes:[
        {...executionWire.nodes[0], round:3, retained_from_round:value},
      ]});
      expect(nodes[0]?.retainedFromRound).toBe(value === 2 ? 2 : undefined);
    }
  });
  it("sends the exact observed dispatch when a stopped run is explicitly confirmed",async()=>{
    const request=vi.spyOn(ApiClient.prototype,"requestJSON").mockResolvedValue(executionWire);
    await workflowApi.executionAction("doc","reconcile",{version:2,confirmedStops:[{taskId:"run",dispatchedAt:"2026-11-12T12:00:00.123456Z"}]});
    expect(request).toHaveBeenLastCalledWith(expect.stringContaining("/execution/reconcile"),expect.objectContaining({body:JSON.stringify({version:2,confirmed_stops:[{task_id:"run",dispatched_at:"2026-11-12T12:00:00.123456Z"}]})}));
    expect(workflowExecutionSchema.parse({...executionWire,waiting_runs:[{task_id:"run"}]}).waitingRuns[0]).toMatchObject({canConfirmStopped:false,dispatchedAt:null});
    expect(workflowExecutionSchema.safeParse({...executionWire,waiting_runs:[{task_id:"run",can_confirm_stopped:"yes"}]}).success).toBe(false);
  });
  it("keeps valid delivery receipts when an older or newer server omits or adds statuses", () => {
    expect(workflowExecutionSchema.parse(executionWire).nodes[0]?.reworkDeliveries).toBeUndefined();
    const receipt = { reason: "Add a boundary test", status: "pending" };
    const node = { ...executionWire.nodes[0], rework_deliveries: [receipt, { reason: "Newer status", status: "new" }, null] };
    expect(workflowExecutionSchema.parse({ ...executionWire, nodes: [node] }).nodes[0]?.reworkDeliveries).toEqual([receipt]);
  });
  it("keeps merged rework requirements readable and optional across server versions",()=>{
    expect(workflowExecutionSchema.parse(executionWire).nodes[0]?.reworkRequests).toEqual([]);
    expect(workflowExecutionSchema.parse({...executionWire,nodes:[{...executionWire.nodes[0],rework_requests:["Keep API compatibility"]}]}).nodes[0]?.reworkRequests).toEqual(["Keep API compatibility"]);
    expect(workflowExecutionSchema.safeParse({...executionWire,nodes:[{...executionWire.nodes[0],rework_requests:[42]}]}).success).toBe(false);
  });
  it("normalizes batch facts and tolerates future states without inventing permission", () => {
    const parsed = workflowExecutionSchema.parse({ ...executionWire, state: "future_state" });
    expect(parsed).toMatchObject({ state: "future_state", planHash: "plan-hash", confirmedBy: null });
    expect(parsed.nodes[0]).toMatchObject({ nodeId: "n", issueId: "issue", round: 1, inputRounds: {} });
    expect(parsed.issueFacts[0]).toMatchObject({ id: "issue", revision: 3, assigneeId: null });
    expect(workflowExecutionSchema.safeParse({ ...executionWire, version: "2" }).success).toBe(false);
  });
  it("fails closed on malformed execution reads and action receipts", async () => {
    vi.spyOn(ApiClient.prototype, "requestJSON").mockResolvedValue({ state: "active" });
    await expect(workflowApi.execution("doc")).rejects.toThrow("Invalid workflow execution response");
    await expect(workflowApi.executionAction("doc", "confirm", { planHash: "hash" })).rejects.toThrow("Invalid workflow execution response");
  });
  it("sends acceptance with its observed round and issue revision", async () => {
    const request = vi.spyOn(ApiClient.prototype, "requestJSON").mockResolvedValue(executionWire);
    await workflowApi.executionAction("doc/id", "accept", { version: 2, nodeId: "n", round: 1, issueRevision: 3 });
    expect(request).toHaveBeenCalledWith("/api/seeyon/workflows/references/doc%2Fid/execution/accept", {
      method: "POST", body: JSON.stringify({version:2,round:1,node_id:"n",issue_revision:3}),
    });
  });
});
describe("workflow API boundary", () => {
  it("separates direct references from inherited read-only issue context", async () => {
    const request = vi.spyOn(ApiClient.prototype, "requestJSON").mockResolvedValue([wire]);
    expect((await workflowApi.references({ issueId: "child" }, true))[0]?.id).toBe("doc");
    expect(request.mock.calls[0]?.[0]).toBe("/api/seeyon/workflows/references?issue_id=child&inherit=true");
    await workflowApi.references({ issueId: "child" });
    expect(request.mock.calls[1]?.[0]).not.toContain("inherit=true");
    request.mockResolvedValueOnce([{ id: "malformed" }]);
    await expect(workflowApi.references({ issueId: "child" }, true)).rejects.toThrow("Invalid workflow references response");
  });
  it("defaults absent optional response fields and normalizes wire names", () => {
    const d = documentSchema.parse(wire);
    expect(d.activeRevision).toBeNull();
    expect(d.projectRequired).toBe(false);
    expect(d.published).toBe(false);
    expect(d.workspaceId).toBe("ws");
    expect(d.graph.nodes[0]!.issueId).toBe("issue");
    expect(d.graph.nodes[0]!.requiresConfirmation).toBe(true);
    expect(graphToWire(d.graph).nodes[0]!.issue_id).toBe("issue");
  });
  it.each([undefined, null, "", 42, {}])("keeps legacy documents readable when the optional plan hash is malformed: %j", (active_plan_hash) => {
    expect(documentSchema.parse({ ...wire, active_plan_hash }).activePlanHash).toBeUndefined();
  });
  it("preserves a server plan hash for semantic confirmation fencing", () => {
    expect(documentSchema.parse({ ...wire, active_plan_hash: "plan-hash" }).activePlanHash).toBe("plan-hash");
  });
  it("keeps unknown actor types readable but fails product validation", () => {
    const d = documentSchema.parse({
      ...wire,
      graph: {
        nodes: [
          {
            ...wireGraph.nodes[0],
            assignee: { type: "future_actor", id: "x" },
          },
        ],
      },
    });
    expect(d.graph.nodes[0]!.assignee?.type).toBe("future_actor");
  });
  it("fails closed for a malformed config response", async () => {
    vi.spyOn(ApiClient.prototype, "requestJSON").mockResolvedValueOnce({
      enabled: "yes",
    });
    await expect(workflowApi.config()).rejects.toThrow("Invalid workflow config response");
  });
  it("does not report a malformed save response as successful", async () => {
    vi.spyOn(ApiClient.prototype, "requestJSON").mockResolvedValueOnce({
      id: "doc",
    });
    await expect(
      workflowApi.createTemplate("Plan", { nodes: [], edges: [] }),
    ).rejects.toThrow("Invalid workflow response");
  });
  it("sends the edited graph with template provenance", async () => {
    const request = vi
      .spyOn(ApiClient.prototype, "requestJSON")
      .mockResolvedValueOnce(wire);
    const g = documentSchema.parse(wire).graph;
    g.nodes[0]!.title = "Updated";
    await workflowApi.createReference("Plan", g, {}, "template");
    expect(JSON.parse(String(request.mock.calls[0]![1]!.body))).toMatchObject({
      template_id: "template",
      graph: {
        nodes: [
          { title: "Updated", issue_id: "issue", requires_confirmation: true },
        ],
      },
    });
  });
  it("normalizes server node errors and ignores malformed failure bodies", () => {
    expect(
      workflowFailure(
        new ApiError("invalid", 422, "", {
          error: "workflow_invalid",
          problems: [
            {
              node_id: "node-2",
              field: "assignee",
              message: "Choose an available agent",
            },
          ],
        }),
      ),
    ).toEqual({
      error: "workflow_invalid",
      problems: [
        {
          nodeId: "node-2",
          field: "assignee",
          message: "Choose an available agent",
        },
      ],
    });
    expect(
      workflowFailure(new ApiError("invalid", 422, "", { problems: "bad" })),
    ).toEqual({ problems: [] });
  });
});

it("reads project locks and preserves the stable error code behind a readable server message", async () => {
  expect(documentSchema.parse(wire)).toMatchObject({projectId:null,projectLocked:false});
  expect(documentSchema.parse({...wire,project_id:"project",project_locked:true})).toMatchObject({projectId:"project",projectLocked:true});
  expect(documentSchema.safeParse({...wire,project_locked:"yes"}).success).toBe(false);
  expect(workflowFailure(new ApiError("项目锁定",409,"",{error:"项目锁定",code:"workflow_project_locked",problems:null})).error).toBe("workflow_project_locked");
});


it("parses a required project and keeps workflow-level details in the wire graph", () => {
  const d = documentSchema.parse({ ...wire, project_id: "project", project_required: true,
    graph: { ...wireGraph, description: "Branch release/1.4; version v1.4.2" } });
  expect(d.projectRequired).toBe(true);
  expect(d.graph.description).toContain("release/1.4");
  expect(graphToWire(d.graph).description).toBe(d.graph.description);
  expect(documentSchema.safeParse({ ...wire, project_required: "yes" }).success).toBe(false);
});

it("preserves released nodes and authoritative allowed actions while rejecting malformed action lists", () => {
  const parsed = workflowExecutionSchema.parse({...executionWire,allowed_actions:["pause"],nodes:[{node_id:"n",round:1,state:"released",allowed_actions:["retry","takeover"]}]});
  expect(parsed.allowedActions).toEqual(["pause"]);
  expect(parsed.nodes[0]).toMatchObject({state:"released",allowedActions:["retry","takeover"]});
  expect(workflowExecutionSchema.safeParse({...executionWire,allowed_actions:"pause"}).success).toBe(false);
  expect(workflowExecutionSchema.safeParse({...executionWire,nodes:[{node_id:"n",round:1,state:"blocked",allowed_actions:[42]}]}).success).toBe(false);
  expect(workflowExecutionSchema.parse(executionWire).allowedActions).toBeUndefined();
});

it.each(["takeover","retry"] as const)("sends the observed execution version and node to %s", async (action) => {
  const fetch = vi.spyOn(globalThis,"fetch").mockResolvedValue(new Response(JSON.stringify(executionWire),{status:200,headers:{"Content-Type":"application/json"}}));
  await workflowApi.executionAction("doc",action,{version:2,nodeId:"n"});
  expect(fetch).toHaveBeenCalledWith(expect.stringContaining(`/execution/${action}`),expect.objectContaining({method:"POST",body:JSON.stringify({version:2,node_id:"n"})}));
});

it("batches 200 issue facts into one request and rejects malformed facts", async () => {
  const fetch=vi.spyOn(globalThis,"fetch").mockResolvedValue(new Response(JSON.stringify([{id:"issue",status:"done",status_category:"done"}]),{status:200}));
  const ids=Array.from({length:200},(_,index)=>`issue-${index}`);
  expect(await workflowApi.issueFacts(ids)).toMatchObject([{id:"issue",statusCategory:"done"}]);
  expect(fetch).toHaveBeenCalledTimes(1);
  expect(fetch).toHaveBeenCalledWith(expect.stringContaining("/issue-facts"),expect.objectContaining({body:JSON.stringify({issue_ids:ids})}));
  fetch.mockResolvedValueOnce(new Response(JSON.stringify([{id:"issue",status:42}]),{status:200}));
  await expect(workflowApi.issueFacts(ids)).rejects.toThrow("Invalid workflow issue facts response");
});

it("accepts null action lists from older serializers without losing execution progress",()=>{
  const result=workflowExecutionSchema.parse({...executionWire,allowed_actions:null,nodes:[{...executionWire.nodes[0],allowed_actions:null}]});
  expect(result.allowedActions).toBeUndefined();
  expect(result.nodes[0]?.allowedActions).toBeUndefined();
  expect(result.state).toBe("active");
});

describe("workflow library response", () => {
  it("keeps the issue and selected source revision in a paged read", async () => {
    const request = vi.spyOn(ApiClient.prototype, "requestJSON").mockResolvedValue({
      items: [{ document_id: "ref", issue_id: "issue", identifier: "EX-524", title: "通讯录", parent_title: "通讯录", state: "active", round: 0, source_template_revision: 3, in_review_at:"invalid" }],
      next: "previous-issue",
    });
    const instance = (await workflowApi.library("runs","template","")).items[0]!;
    expect(instance.source_template_revision).toBe(3);
    expect(instance.in_review_at).toBeUndefined();
    expect(request.mock.calls[0]![0]).toBe("/api/seeyon/workflows/library?view=runs&template=template");
    request.mockResolvedValue({items: [],next:""});
    await workflowApi.library("decisions","","next");
    expect(request.mock.calls.at(-1)?.[0]).toBe("/api/seeyon/workflows/library?view=decisions&before=next");
    request.mockResolvedValue({items:"broken"});
    await expect(workflowApi.library("assigned","","")).rejects.toThrow("Invalid workflow library response");
    await expect(workflowApi.library("mine","","")).rejects.toThrow("Invalid workflow library response");
  });
});

it("old servers retain template editing while workspace-wide library views are undisclosed", async () => {
  const request = vi.spyOn(ApiClient.prototype, "requestJSON");
  request.mockResolvedValue({ enabled: true });
  expect(await workflowApi.config()).toEqual({ enabled: true });
  request.mockResolvedValue({enabled:true,supports_workflow_decisions:"true"});
  expect((await workflowApi.config()).supports_workflow_decisions).toBeUndefined();
  request.mockResolvedValue({enabled:true,supports_workflow_decisions:true});
  expect((await workflowApi.config()).supports_workflow_decisions).toBe(true);
  request.mockResolvedValue({ enabled: true, supports_workflow_library: true, supports_status_intent: true });
  expect(await workflowApi.config()).toEqual({ enabled: true, supports_workflow_library: true, supports_status_intent: true });
});

it("looks up the template panel independently of a running instance", async () => {
  const request = vi.spyOn(ApiClient.prototype, "requestJSON");
  request.mockResolvedValueOnce({ session_id: "" }).mockResolvedValueOnce({ session_id: 3 });
  expect(await workflowApi.panelChat("a/b", "mika&", "template")).toBe("");
  expect(request).toHaveBeenCalledWith(
    "/api/seeyon/workflows/templates/a%2Fb/panel-chat?agent_id=mika%26",
    expect.objectContaining({ method: "GET" }),
  );
  await expect(workflowApi.panelChat("a", "mika", "template")).rejects.toThrow("Invalid workflow chat response");
});

it("distinguishes a new workflow conversation from an invalid chat lookup", async () => {
  const id = "019b9af4-1880-7fcc-9e2f-6a93fcb997b4";
  const reply = (session_id: unknown) => new Response(JSON.stringify({session_id}), {status: 200});
  const fetch = vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(reply("")).mockResolvedValueOnce(reply(id)).mockResolvedValueOnce(reply("not-a-session"));
  expect(await workflowApi.panelChat("doc", "agent")).toBe("");
  expect(await workflowApi.panelChat("doc", "agent")).toBe(id);
  await expect(workflowApi.panelChat("doc", "agent")).rejects.toThrow("Invalid workflow chat response");
  expect(fetch).toHaveBeenCalledWith(expect.stringContaining("/references/doc/panel-chat?agent_id=agent"), expect.anything());
  expect(documentSchema.parse({...wire, panel_chat:true}).panelChat).toBe(true);
  expect(documentSchema.parse({...wire, panel_chat:"bad"}).panelChat).toBeUndefined();
});
